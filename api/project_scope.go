package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func (h *Handler) canManageProject(u *model.WorkbenchUser) bool {
	if h.project != nil {
		return service.CanManageProject(h.svc.GetProject(h.project.ID), u)
	}
	return u != nil && u.Role == model.RoleAdmin
}

func projectScopedRoute(path string) bool {
	switch path {
	case localBridgePrefix + "pair-token", localBridgePrefix + "status",
		"/api/events", "/api/health", "/api/auth/options", "/api/auth/login", "/api/auth/mock-login",
		"/api/auth/me", "/api/auth/logout", "/api/system-config", "/api/personal-config",
		"/api/ai-config", "/api/ai-config/test", "/api/admin/users", "/api/admin/users/",
		"/api/proxy-config", "/api/proxy-config/test",
		"/api/projects", "/api/projects/global-links", "/api/projects/global-links/remove",
		"/api/project-users", "/api/feishu/chats", "/api/feishu/bot-chats",
		"/api/feishu/auth/status", "/api/feishu/oauth/url", "/api/feishu/oauth/callback",
		"/api/feishu/auth/token", "/api/feishu/auth/clear", "/api/project-profile/copy",
		"/api/config-center/":
		return false
	default:
		return true
	}
}

// allowProjectIDQuery 无项目头时，允许用 ?project_id= 指定项目作用域的路径。
func allowProjectIDQuery(pattern string, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case pattern == "/api/project-background/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return true
	case pattern == "/api/media-proxy" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return true
	case pattern == "/api/lists/" && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/record-link/"):
		return true
	case (pattern == "/api/conversations/" || pattern == "/api/comm-chats/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.URL.Path, "/resources/"):
		return true
	case pattern == "/api/comm-chats/" && r.Method == http.MethodHead:
		return true
	case pattern == "/api/conversations/" && (r.Method == http.MethodPut || r.Method == http.MethodPost) && strings.HasSuffix(path, "/archive"):
		return true
	default:
		return false
	}
}

func (h *Handler) projectRoute(pattern string, fn func(*Handler, http.ResponseWriter, *http.Request), public bool) http.HandlerFunc {
	handler := h.guard(func(w http.ResponseWriter, r *http.Request) { fn(h, w, r) }, public)
	if public || !projectScopedRoute(pattern) {
		return handler
	}
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get("X-Workbench-Project"))
		if pattern == "/api/workspace/links" || pattern == "/api/workspace/links/remove" {
			queryID := strings.TrimSpace(r.URL.Query().Get("project_id"))
			if id != "" && queryID != "" && id != queryID {
				h.error(w, http.StatusNotFound, "项目不存在")
				return
			}
			if id == "" {
				id = queryID
			}
		} else if id == "" && allowProjectIDQuery(pattern, r) {
			id = strings.TrimSpace(r.URL.Query().Get("project_id"))
		}
		if id == "" {
			user, ok := h.authenticate(r)
			if !ok {
				h.loginRequired(w)
				return
			}
			if !service.CanAccessProject(h.svc.GetProject("default"), user) {
				h.error(w, http.StatusForbidden, "无权访问该项目")
				return
			}
			handler(w, r)
			return
		}
		user, ok := h.authenticate(r)
		if !ok {
			h.loginRequired(w)
			return
		}
		p := h.svc.GetProject(id)
		if !service.CanAccessProject(p, user) {
			h.error(w, http.StatusNotFound, "项目不存在或无权访问")
			return
		}
		ws, cfg, err := h.svc.ProjectService(id)
		if err != nil {
			h.error(w, http.StatusInternalServerError, "加载项目失败")
			return
		}
		child := &Handler{bridgeHub: h.bridgeHub, svc: ws, cfg: cfg, project: p, assumeUser: h.assumeUser, checkChatMember: h.checkChatMember}
		child.guard(func(w http.ResponseWriter, r *http.Request) { fn(child, w, r) }, false)(w, r)
	}
}

func (h *Handler) handleSystemSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": h.cfg.ToSafeWeb().Feishu})
	case http.MethodPut:
		in := h.cfg.ToSafeWeb().Feishu
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		if err := h.cfg.UpdateSystemFromWeb(in); err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": h.cfg.ToSafeWeb().Feishu})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handlePersonalSettings(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": config.MaskDeveloperProfile(h.svc.GetDevProfile(actor.OpenID))})
	case http.MethodPut:
		var profile model.DeveloperProfile
		if err := json.NewDecoder(r.Body).Decode(&profile); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		saved, err := h.svc.SaveDevProfile(actor, profile)
		if err != nil {
			h.serviceError(w, http.StatusInternalServerError, "保存个人配置失败：", err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": config.MaskDeveloperProfile(saved)})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleProjectSettings(w http.ResponseWriter, r *http.Request) {
	u, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		in := h.cfg.ToSafeWeb()
		var req struct {
			Feishu struct {
				GroupChatID string `json:"group_chat_id"`
				GroupName   string `json:"group_name"`
			} `json:"feishu"`
			Bitable config.BitableConfig `json:"bitable"`
		}
		req.Feishu.GroupChatID, req.Feishu.GroupName = in.Feishu.GroupChatID, in.Feishu.GroupName
		req.Bitable = in.Bitable
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		// 协同群在新建项目时关联、关联后不可修改：忽略请求里的群配置
		in.Bitable = req.Bitable
		if err := h.svc.SaveProjectSettings(in); err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": h.safeConfigFor(u)})
}

func (h *Handler) handleProjectProfile(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		profile := h.svc.GetProjectDevProfile(actor.OpenID)
		view := config.MaskDeveloperProfile(profile)
		// Only the explicit personal editor requests the raw notes. Internal reads
		// by the configuration assistant use the masked endpoint.
		if r.URL.Query().Get("edit") == "1" {
			w.Header().Set("Cache-Control", "private, no-store")
			view.ConnectionNotes = profile.ConnectionNotes
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": view})
	case http.MethodPut:
		var req model.DeveloperProfile
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		profile, err := h.svc.SaveProjectDevProfile(actor, req)
		if err != nil {
			h.serviceError(w, http.StatusInternalServerError, "保存项目个人配置失败：", err)
			return
		}
		view := config.MaskDeveloperProfile(profile)
		if r.URL.Query().Get("edit") == "1" {
			w.Header().Set("Cache-Control", "private, no-store")
			view.ConnectionNotes = profile.ConnectionNotes
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": view})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}
