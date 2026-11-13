package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

// handleProjects GET /api/projects 获取项目列表；POST /api/projects 新增或保存项目
func (h *Handler) handleProjects(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		projects := h.svc.ListProjects()
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": projects})
	case http.MethodPost:
		var p model.Project
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		if err := h.svc.SaveProject(actor, &p); err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": p})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleProjectGlobalLinkAdd POST /api/projects/global-links (添加)
func (h *Handler) handleProjectGlobalLinkAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	actor := service.ActorFromUser(userFrom(r))
	var req struct {
		ProjectID string              `json:"project_id"`
		Link      model.WorkspaceLink `json:"link"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if err := h.svc.AddProjectGlobalLink(actor, req.ProjectID, req.Link); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0})
}

// handleProjectGlobalLinkRemove POST /api/projects/global-links/remove 移除全局项
func (h *Handler) handleProjectGlobalLinkRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	actor := service.ActorFromUser(userFrom(r))
	var req struct {
		ProjectID string `json:"project_id"`
		LinkID    string `json:"link_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	req.LinkID = strings.TrimSpace(req.LinkID)
	if err := h.svc.RemoveProjectGlobalLink(actor, req.ProjectID, req.LinkID); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0})
}
