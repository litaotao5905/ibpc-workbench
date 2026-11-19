package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func (h *Handler) handleProjectBackgroundFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/project-background/")
	if r.Method == http.MethodGet && r.URL.Query().Get("open") == "feishu" {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(90 * time.Second))
		driveURL, err := h.svc.ResolveProjectBackgroundFeishuURL(service.ActorFromUser(userFrom(r)).OpenID, id)
		if err == nil && driveURL != "" {
			w.Header().Set("Cache-Control", "private, no-store")
			http.Redirect(w, r, driveURL, http.StatusFound)
			return
		}
		meta, _, bgErr := h.svc.ProjectBackgroundFile(id)
		if bgErr != nil {
			h.error(w, http.StatusNotFound, "项目背景文件不存在")
			return
		}
		log.Printf("⚠️ 项目背景转存飞书失败，回退直接下载 (%s): %v", meta.Name, err)
	}
	meta, resource, err := h.svc.ProjectBackgroundFile(id)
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
