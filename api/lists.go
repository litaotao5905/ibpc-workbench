package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/service"
)

// listSyncWait 手工同步 ?wait=1 时最多等待的时长
const listSyncWait = 60 * time.Second

// handleLists GET 清单定义列表（登录用户）；POST 新增（管理员）
func (h *Handler) handleLists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"lists": h.svc.ListDefs()}})
	case http.MethodPost:
		u, ok := h.requireAdmin(w, r)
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
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "清单已新增", "data": map[string]interface{}{"list": d}})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleListsReorder POST {ids:[…]} 调整菜单顺序（管理员）
func (h *Handler) handleListsReorder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if _, ok := h.requireAdmin(w, r); !ok {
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
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已保存并回写多维表格", "data": map[string]interface{}{"record": rec}})
		return
	}
	switch action {
	case "records":
		h.handleNewListRecord(w, r, id)
	case "ai-assist":
		h.handleListAIAssist(w, r, id)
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
		h.writeListData(w, id)
	case "sync":
		if r.Method != http.MethodPost {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		openID := ""
		if u := userFrom(r); u != nil {
			openID = u.OpenID
		}
		started := h.svc.TriggerListSync(id, openID)
		if r.URL.Query().Get("wait") == "1" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(listSyncWait + 15*time.Second))
			h.svc.WaitListSync(id, listSyncWait)
		}
		_ = started
		h.writeListData(w, id)
	default:
		h.error(w, http.StatusNotFound, "Not found")
	}
}

func (h *Handler) handleListDef(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"list": h.svc.GetListDef(id)}})
	case http.MethodPut:
		u, ok := h.requireAdmin(w, r)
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
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "清单已保存", "data": map[string]interface{}{"list": d}})
	case http.MethodDelete:
		if _, ok := h.requireAdmin(w, r); !ok {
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

func (h *Handler) writeListData(w http.ResponseWriter, id string) {
	c, syncing, err := h.svc.ListData(id)
	if err != nil {
		h.error(w, http.StatusNotFound, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{
		"list": h.svc.GetListDef(id), "fields": c.Fields, "records": c.Records,
		"last_synced_at": c.LastSyncedAt, "last_error": c.LastError, "last_error_at": c.LastErrorAt, "syncing": syncing,
	}})
}

// handleListItems GET 全部可配置清单本地缓存条目（新建会话「关联条目」跨清单候选）
func (h *Handler) handleListItems(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	items := h.svc.AllListItems()
	if items == nil {
		items = []service.ListItem{}
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"items": items}})
}
