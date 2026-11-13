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
		user := userFrom(r)
		type projectView struct {
			*model.Project
			CanManage bool `json:"can_manage"`
		}
		projects := make([]projectView, 0)
		for _, project := range h.svc.ListProjects() {
			admin := service.CanManageProject(project, user)
			if user != nil && !service.CanAccessProject(project, user) {
				continue
			}
			if !admin {
				project.MemberIDs, project.AdminIDs = nil, nil
				project.AppToken, project.TableID, project.GroupChatID = "", "", ""
				project.BitableSettings = nil
			}
			projects = append(projects, projectView{project, admin})
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": projects})
	case http.MethodPost:
		var p model.Project
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		user := userFrom(r)
		if user == nil || (p.ID == "" && user.Role != model.RoleAdmin) ||
			(p.ID != "" && !service.CanManageProject(h.svc.GetProject(p.ID), user)) {
			h.error(w, http.StatusForbidden, "需要项目管理员权限")
			return
		}
		if p.ID == "default" {
			p.AdminIDs = nil
		}
		if old := h.svc.GetProject(p.ID); p.ID != "" && old != nil {
			// Data-source edits use /api/project-config so role and source changes remain independent.
			p.AppToken, p.TableID, p.GroupChatID, p.GroupName = old.AppToken, old.TableID, old.GroupChatID, old.GroupName
			p.BitableSettings = old.BitableSettings
			if p.MemberIDs == nil {
				p.MemberIDs = old.MemberIDs
			}
			if p.ID != "default" && (p.AdminIDs == nil || user.Role != model.RoleAdmin) {
				p.AdminIDs = old.AdminIDs
			}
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
	if !service.CanManageProject(h.svc.GetProject(req.ProjectID), userFrom(r)) {
		h.error(w, http.StatusForbidden, "需要项目管理员权限")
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
	if !service.CanManageProject(h.svc.GetProject(req.ProjectID), userFrom(r)) {
		h.error(w, http.StatusForbidden, "需要项目管理员权限")
		return
	}
	if err := h.svc.RemoveProjectGlobalLink(actor, req.ProjectID, req.LinkID); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0})
}
