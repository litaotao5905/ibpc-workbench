package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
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
			project.GroupChatID, project.GroupName = h.svc.ProjectChat(project)
			if !admin {
				project.MemberIDs, project.AdminIDs, project.InsightMemberIDs = nil, nil, nil
				project.MemberRoles = nil
				project.AppToken, project.TableID, project.GroupChatID = "", "", ""
				project.BitableSettings = nil
				project.CommChats = nil
			}
			projects = append(projects, projectView{project, admin})
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": projects})
	case http.MethodPost:
		var req struct {
			model.Project
			RemoveBackgroundIDs []string `json:"remove_background_ids"`
		}
		uploads, err := readMultipartAttachments(w, r)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		if r.MultipartForm != nil {
			err = json.Unmarshal([]byte(r.PostFormValue("request")), &req)
		} else {
			err = json.NewDecoder(r.Body).Decode(&req)
		}
		if err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		p := req.Project
		user := userFrom(r)
		var old *model.Project
		if p.ID != "" {
			old = h.svc.GetProject(p.ID)
		}
		if user == nil || (p.ID == "" && user.Role != model.RoleAdmin) ||
			(p.ID != "" && !service.CanManageProject(old, user)) {
			h.error(w, http.StatusForbidden, "需要项目管理员权限")
			return
		}
		if old != nil {
			p.UpdatedAt = old.UpdatedAt
			if p.CommChats == nil {
				p.CommChats = old.CommChats
			}
			// Data-source edits use /api/project-config so role and source changes remain independent.
			// 协同群首次关联后不可修改；尚未关联的项目允许补关联一次（由 SaveProject 校验）。
			p.AppToken, p.TableID = old.AppToken, old.TableID
			if old.GroupChatID != "" {
				p.GroupChatID, p.GroupName = old.GroupChatID, old.GroupName
			}
			p.BitableSettings = old.BitableSettings
			if p.MemberIDs == nil {
				p.MemberIDs = old.MemberIDs
			}
			if p.AdminIDs == nil || user.Role != model.RoleAdmin {
				p.AdminIDs = old.AdminIDs
			}
			if p.MemberRoles == nil {
				p.MemberRoles = old.MemberRoles
			}
			// Dashboard access grants are managed only by the dedicated insight permission endpoint.
			p.InsightMemberIDs = old.InsightMemberIDs
		}
		p.MemberRoles = sanitizeProjectMemberRoles(&p)
		if err := h.svc.SaveProjectBackground(actor, &p, uploads, req.RemoveBackgroundIDs); err != nil {
			if errors.Is(err, storage.ErrProjectChanged) {
				h.error(w, http.StatusConflict, err.Error())
				return
			}
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": p})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func sanitizeProjectMemberRoles(p *model.Project) map[string]string {
	if len(p.MemberRoles) == 0 {
		return nil
	}
	roles := make(map[string]string)
	for _, id := range p.MemberIDs {
		if id == "" {
			continue
		}
		switch role := p.MemberRoles[id]; role {
		case "member", "dev", "qa", "pm", "executive":
			roles[id] = role
		}
	}
	for _, id := range p.AdminIDs {
		if id != "" && p.MemberRoles[id] == "admin" {
			roles[id] = "admin"
		} else {
			delete(roles, id)
		}
	}
	return roles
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

// handleProjectUsers GET /api/project-users 维护项目成员时的候选人：工作台已开通账号（姓名、open_id、系统角色）。
// 系统管理员或任一项目的项目管理员可读。
func (h *Handler) handleProjectUsers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	user := userFrom(r)
	allowed := user != nil && user.Role == model.RoleAdmin
	for _, p := range h.svc.ListProjects() {
		if allowed {
			break
		}
		allowed = service.CanManageProject(p, user)
	}
	if !allowed {
		h.error(w, http.StatusForbidden, "需要项目管理员权限")
		return
	}
	out := make([]map[string]string, 0)
	for _, u := range h.svc.ListWorkbenchUsers() {
		out = append(out, map[string]string{"open_id": u.OpenID, "name": u.Name, "en_name": u.EnName, "role": u.Role})
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": out})
}

// handleFeishuChats GET /api/feishu/chats 新建项目时可关联的飞书群（以登录人身份查询其所在的群），仅系统管理员。
func (h *Handler) handleFeishuChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	chats, err := h.svc.ListProjectChatOptions()
	if err != nil {
		h.error(w, http.StatusBadGateway, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": chats})
}

func (h *Handler) handleBotChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
		return
	}
	user := userFrom(r)
	allowed := user != nil && user.Role == model.RoleAdmin
	for _, p := range h.svc.ListProjects() {
		if allowed {
			break
		}
		allowed = service.CanManageProject(p, user)
	}
	if !allowed {
		h.error(w, http.StatusForbidden, "需要项目管理员权限")
		return
	}
	chats, err := h.svc.ListBotChatOptions()
	if err != nil {
		h.serviceError(w, http.StatusBadGateway, "读取机器人所在群失败：", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": chats})
}
