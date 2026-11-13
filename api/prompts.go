package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"ibpc-workbench/config"
	"ibpc-workbench/service"
)

// handleMyPrompts GET 本项目各发起位置的管理员模板与我的模板；PUT {menu_id, template, skill_ids} 保存我的模板（template 为空=恢复默认）
func (h *Handler) handleMyPrompts(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		menus, err := h.svc.PromptMenus(actor)
		if err != nil {
			h.serviceError(w, http.StatusBadRequest, "", err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"menus": menus}})
	case http.MethodPut:
		var req struct {
			MenuID   string   `json:"menu_id"`
			Template string   `json:"template"`
			SkillIDs []string `json:"skill_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		if err := h.svc.SavePersonalPrompt(actor, req.MenuID, req.Template, req.SkillIDs); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, service.ErrPromptMenuNotFound) {
				status = http.StatusNotFound
			}
			h.error(w, status, err.Error())
			return
		}
		menus, _ := h.svc.PromptMenus(actor)
		h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": "已保存", "data": map[string]any{"menus": menus}})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleMySkills GET 本项目我的 Skill；POST multipart（file + name）上传一个
func (h *Handler) handleMySkills(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		list, err := h.svc.ListPersonalSkills(actor)
		if err != nil {
			h.serviceError(w, http.StatusBadRequest, "", err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"skills": list}})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 21<<20)
		if err := r.ParseMultipartForm(21 << 20); err != nil {
			h.error(w, http.StatusBadRequest, "读取上传内容失败（文件可能超过 20MB）")
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			h.error(w, http.StatusBadRequest, "请选择要上传的 Skill 文件")
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, 20<<20+1))
		f.Close()
		if err != nil {
			h.error(w, http.StatusBadRequest, "读取上传文件失败")
			return
		}
		sk, err := h.svc.AddPersonalSkill(actor, r.FormValue("name"), service.UploadFile{Name: hdr.Filename, Data: data})
		if err != nil {
			h.serviceError(w, http.StatusBadRequest, "", err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": "已上传", "data": map[string]any{"skill": sk}})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleMySkillByID DELETE /api/my/skills/{id}
func (h *Handler) handleMySkillByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/my/skills/"), "/")
	if err := h.svc.DeletePersonalSkill(service.ActorFromUser(userFrom(r)), id); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": "已删除"})
}

// handleProjectProfileCopy POST {from_project_id, to_project_id}：把本人在来源项目的开发机与 Git 复制到目标项目（两个项目都须有权访问）
func (h *Handler) handleProjectProfileCopy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		From string `json:"from_project_id"`
		To   string `json:"to_project_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	user := userFrom(r)
	for _, id := range []string{req.From, req.To} {
		if id = strings.TrimSpace(id); id == "" {
			id = "default"
		}
		if !service.CanAccessProject(h.svc.GetProject(id), user) {
			h.error(w, http.StatusNotFound, "项目不存在或无权访问")
			return
		}
	}
	p, err := h.svc.CopyDevProfile(service.ActorFromUser(user), req.From, req.To)
	if err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": "已复制", "data": config.MaskDeveloperProfile(p)})
}
