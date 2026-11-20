package api

import (
	"errors"
	"net/http"
	"strings"

	"ibpc-workbench/service"
)

func (h *Handler) handleQueryPlan(w http.ResponseWriter, r *http.Request) {
	h.knowledgeHeaders(w)
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var in struct {
		Question string `json:"question"`
	}
	if err := memoryDecode(r, &in); err != nil {
		h.error(w, http.StatusBadRequest, service.ErrQueryInvalid.Error())
		return
	}
	plan := service.PlanQuery(in.Question)
	plan.ProjectID = "default"
	if h.project != nil && h.project.ID != "" {
		plan.ProjectID = h.project.ID
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": plan})
}

func (h *Handler) handleStructuredQuery(w http.ResponseWriter, r *http.Request) {
	h.knowledgeHeaders(w)
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var in service.StructuredQueryInput
	if err := memoryDecode(r, &in); err != nil {
		h.error(w, http.StatusBadRequest, service.ErrQueryInvalid.Error())
		return
	}
	result, err := h.svc.StructuredQuery(r.Context(), userFrom(r).OpenID, in)
	if err != nil {
		h.knowledgeError(w, err)
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": result})
}

func (h *Handler) handleKnowledgeSources(w http.ResponseWriter, r *http.Request) {
	h.knowledgeHeaders(w)
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	sources, err := h.svc.KnowledgeSources(userFrom(r).OpenID)
	if err != nil {
		h.knowledgeError(w, err)
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": sources})
}

func (h *Handler) knowledgeHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Cookie")
	w.Header().Add("Vary", "X-Workbench-Project")
}

func (h *Handler) knowledgeError(w http.ResponseWriter, err error) {
	switch service.QueryErrorCode(err) {
	case service.QueryAuthInvalid:
		h.viewerScopeError(w, err)
	case service.QuerySourcesUnverified:
		h.error(w, http.StatusConflict, "部分来源暂时无法核验，已停止使用未核验的缓存内容")
	case service.QueryAccessDenied:
		h.error(w, http.StatusForbidden, err.Error())
	case service.QueryNotFound:
		h.error(w, http.StatusNotFound, "清单不存在")
	default:
		if errors.Is(err, service.ErrQueryInvalid) {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.error(w, http.StatusInternalServerError, "知识查询失败")
	}
}

func knowledgeRoute(path string) bool {
	return strings.HasPrefix(path, "/api/knowledge/") || path == "/api/ai/query/plan"
}
