package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func (h *Handler) handleProjectBackgroundFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	meta, resource, err := h.svc.ProjectBackgroundFile(strings.TrimPrefix(r.URL.Path, "/api/project-background/"))
	if err != nil {
		h.error(w, http.StatusNotFound, "项目背景文件不存在")
		return
	}
	serveFileResource(w, r, resource, sanitizeDownloadName(meta.Name, "项目背景"))
}

func (h *Handler) handleProjectBackgroundBrief(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	brief, err := h.svc.ProjectBackgroundBrief(r.Context())
	if err != nil {
		message := "AI 暂时无法整理背景资料，请重试"
		if errors.Is(err, service.ErrBackgroundPDFText) {
			message = err.Error()
		}
		h.error(w, http.StatusBadGateway, message)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]string{"brief": brief}})
}

func (h *Handler) handleProjectConnectionCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var draft model.DeveloperProfile
	if err := json.NewDecoder(r.Body).Decode(&draft); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	missing, err := h.svc.CheckProjectConnections(r.Context(), service.ActorFromUser(userFrom(r)), draft)
	if err != nil {
		message := "AI 暂时无法完成连接信息检查"
		if errors.Is(err, service.ErrBackgroundPDFText) {
			message = err.Error()
		}
		h.error(w, http.StatusBadGateway, message)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"missing": missing}})
}
