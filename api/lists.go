package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

// listSyncWait 手工同步 ?wait=1 时最多等待的时长
const listSyncWait = 60 * time.Second

func (h *Handler) requireListManager(w http.ResponseWriter, r *http.Request) (*model.WorkbenchUser, bool) {
	if h.project != nil {
		return h.requireAdmin(w, r)
	}
	u := userFrom(r)
	if !service.CanManageProject(h.svc.GetProject("default"), u) {
		h.error(w, http.StatusForbidden, "需要管理员权限")
		return nil, false
	}
	return u, true
}

// handleLists GET 清单定义列表（登录用户）；POST 新增（管理员）
func (h *Handler) handleLists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		user := userFrom(r)
		if r.URL.Query().Get("manage") == "1" {
			w.Header().Set("Cache-Control", "private, no-store")
			if _, ok := h.requireListManager(w, r); !ok {
				return
			}
			h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"lists": h.svc.ListDefs()}})
			return
		}
		defs, err := h.svc.VisibleListDefs(user.OpenID, user.Role == model.RoleAdmin)
		if err != nil {
			h.viewerScopeError(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"lists": defs}})
	case http.MethodPost:
		u, ok := h.requireListManager(w, r)
		if !ok {
			return
		}
		var in service.ListDefInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		d, err := h.svc.CreateList(service.ActorFromUser(u), in)
		if err != nil {
			h.handleListWriteError(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "清单已新增", "data": map[string]interface{}{"list": d}})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleListWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired) {
		h.serviceError(w, http.StatusUnauthorized, "", err)
		return
	}
	if feishu.IsMissingScopeError(err) {
		h.json(w, http.StatusUnauthorized, map[string]interface{}{
			"code":      codeNeedAuth,
			"need_auth": true,
			"msg":       "当前飞书个人授权缺少知识库读取权限（wiki:wiki:readonly），请点击重新授权后再添加知识库内多维表格",
		})
		return
	}
	h.error(w, http.StatusBadRequest, err.Error())
}

// handleListsReorder POST {ids:[…]} 调整菜单顺序（管理员）
func (h *Handler) handleListsReorder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if _, ok := h.requireListManager(w, r); !ok {
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if err := h.svc.ReorderLists(req.IDs); err != nil {
		h.error(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"lists": h.svc.ListDefs()}})
}

// handleListByID /api/lists/{id}（PUT/DELETE 管理员）、/api/lists/{id}/data（GET）、/api/lists/{id}/sync（POST，?wait=1 最多等 60 秒）
func (h *Handler) handleListByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/lists/"), "/")
	id, action, _ := strings.Cut(rest, "/")
	if id == "" || h.svc.GetListDef(id) == nil {
		h.error(w, http.StatusNotFound, "清单不存在")
		return
	}
	// A navigation request obtains a record-specific link under the viewer's own identity.
	if recordID, found := strings.CutPrefix(action, "record-link/"); found {
		if r.Method != http.MethodGet {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		if !strings.HasPrefix(recordID, "rec") || strings.Contains(recordID, "/") {
			h.error(w, http.StatusBadRequest, "记录编号无效")
			return
		}
		link, err := h.svc.ListRecordShareURL(id, recordID)
		if err != nil {
			h.serviceError(w, http.StatusBadGateway, "无法打开飞书记录：", err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		http.Redirect(w, r, link, http.StatusFound)
		return
	}
	// /api/lists/{id}/records/{recordId}：修改清单里一条记录并回写多维表格
	if strings.HasPrefix(action, "records/") {
		if r.Method != http.MethodPost {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		recordID := strings.TrimPrefix(action, "records/")
		var req struct {
			Fields map[string]string `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		// Verify both row and requested columns with the caller's Feishu token.
		var allowedFields map[string]bool
		if u := userFrom(r); u != nil && !h.svc.ViewerScopeMockMode() {
			visible, scopeErr := h.svc.ViewerSourceSnapshotUnderActor(u.OpenID, id)
			if scopeErr != nil {
				h.viewerScopeError(w, scopeErr)
				return
			}
			rowAllowed := false
			for _, row := range visible.Records {
				if row.RecordID == recordID {
					rowAllowed = true
					break
				}
			}
			if !rowAllowed {
				h.error(w, 403, "无权访问该记录")
				return
			}
			allowedFields = map[string]bool{}
			for _, field := range visible.Fields {
				allowedFields[field.Name] = true
			}
			for name := range req.Fields {
				if !allowedFields[name] {
					h.error(w, 403, "无权修改该字段")
					return
				}
			}
		}
		rec, err := h.svc.UpdateListRecord(id, recordID, req.Fields)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrListNotFound):
				h.error(w, http.StatusNotFound, err.Error())
			case errors.Is(err, service.ErrListNotEditable):
				h.error(w, http.StatusForbidden, err.Error())
			default:
				h.error(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		if allowedFields != nil {
			for name := range rec.Fields {
				if !allowedFields[name] {
					delete(rec.Fields, name)
				}
			}
			for name := range rec.Links {
				if !allowedFields[name] {
					delete(rec.Links, name)
				}
			}
			for name := range rec.Images {
				if !allowedFields[name] {
					delete(rec.Images, name)
				}
			}
			for name := range rec.LinkIDs {
				if !allowedFields[name] {
					delete(rec.LinkIDs, name)
				}
			}
			for name := range rec.UserIDs {
				if !allowedFields[name] {
					delete(rec.UserIDs, name)
				}
			}
			h.svc.InvalidateViewerScope(userFrom(r).OpenID, id)
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已保存并回写多维表格", "data": map[string]interface{}{"record": rec}})
		return
	}
	switch action {
	case "records":
		h.handleNewListRecord(w, r, id)
	case "ai-assist":
		h.handleListAIAssist(w, r, id)
	case "ticket-agent":
		h.handleTicketAgent(w, r, id)
	case "prompt":
		// PUT {template}：管理员设置该菜单的默认提示词（开发清单也走这里）
		if r.Method != http.MethodPut {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		if _, ok := h.requireAdmin(w, r); !ok {
			return
		}
		var req struct {
			Template string `json:"template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		def, err := h.svc.SetListPromptTemplate(id, req.Template)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已保存", "data": map[string]interface{}{"list": def}})
	case "":
		h.handleListDef(w, r, id)
	case "data":
		if r.Method != http.MethodGet {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		h.writeListData(w, r, id)
	case "sync":
		if r.Method != http.MethodPost {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		openID := ""
		if u := userFrom(r); u != nil {
			openID = u.OpenID
		}
		if user := userFrom(r); user != nil && !h.svc.ViewerScopeMockMode() {
			// A member refreshes only their own Feishu-authorized snapshot.
			// Never let a restricted user's read overwrite the privileged shared cache.
			h.svc.RequestViewerScopeRefresh(openID, id)
			h.writeListData(w, r, id)
			return
		}
		started := h.svc.TriggerListSync(id, openID)
		if r.URL.Query().Get("wait") == "1" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(listSyncWait + 15*time.Second))
			h.svc.WaitListSync(id, listSyncWait)
		}
		_ = started
		h.writeListData(w, r, id)
	default:
		h.error(w, http.StatusNotFound, "Not found")
	}
}

func (h *Handler) handleListDef(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		user := userFrom(r)
		if user.Role != model.RoleAdmin {
			if _, err := h.svc.ListDataForViewer(id, user.OpenID, false, false); err != nil {
				h.viewerScopeError(w, err)
				return
			}
		}
		def := h.svc.GetListDef(id)
		if user.Role != model.RoleAdmin && !h.svc.ViewerScopeMockMode() {
			def.AppToken = ""
			def.TableID = ""
			def.ViewID = ""
			def.SourceURL = ""
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"list": def}})
	case http.MethodPut:
		u, ok := h.requireListManager(w, r)
		if !ok {
			return
		}
		var in service.ListDefInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		d, err := h.svc.UpdateList(service.ActorFromUser(u), id, in)
		if err != nil {
			h.handleListWriteError(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "清单已保存", "data": map[string]interface{}{"list": d}})
	case http.MethodDelete:
		if _, ok := h.requireListManager(w, r); !ok {
			return
		}
		if err := h.svc.DeleteList(id); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, service.ErrListNotFound) {
				status = http.StatusNotFound
			}
			h.error(w, status, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "清单已删除"})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) writeListData(w http.ResponseWriter, r *http.Request, id string) {
	user := userFrom(r)
	c, err := h.svc.ListDataForViewer(id, user.OpenID, user.Role == model.RoleAdmin, false)
	syncing := false
	if user != nil && !h.svc.ViewerScopeMockMode() {
		syncing = h.svc.ViewerScopeRefreshing(user.OpenID, id)
	}
	if err != nil {
		h.viewerScopeError(w, err)
		return
	}
	if c == nil {
		h.error(w, http.StatusServiceUnavailable, "清单尚未同步")
		return
	}
	def := h.svc.GetListDef(id)
	if user.Role != model.RoleAdmin && !h.svc.ViewerScopeMockMode() {
		def.AppToken = ""
		def.TableID = ""
		def.ViewID = ""
		def.SourceURL = ""
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{
		"list": def, "fields": c.Fields, "records": c.Records, "partial": c.Partial,
		"last_synced_at": c.LastSyncedAt, "last_error": c.LastError, "last_error_at": c.LastErrorAt, "syncing": syncing,
	}})
}

// handleListItems GET 全部可配置清单本地缓存条目（新建会话「关联条目」跨清单候选）
func (h *Handler) handleListItems(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	user := userFrom(r)
	items, err := h.svc.AllListItemsForViewer(user.OpenID, user.Role == model.RoleAdmin)
	if err != nil {
		h.viewerScopeError(w, err)
		return
	}
	if items == nil {
		items = []service.ListItem{}
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"items": items}})
}
