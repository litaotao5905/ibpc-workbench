package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/service"
)

func isConversationSummaryPath(path string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(path, "/"), "/api/conversations/")
	id, action, hasAction := strings.Cut(rest, "/")
	return ok && hasAction && id != "" && action == "summary"
}

func (h *Handler) handleConversationSummary(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Action       string `json:"action"`
		Instructions string `json:"instructions"`
		Summary      string `json:"summary"`
		SummaryField string `json:"summary_field"`
		service.SummaryTarget
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
	defer cancel()
	u := userFrom(r)
	actor := service.ActorFromUser(u)
	switch req.Action {
	case "generate":
		summary, err := h.svc.GenerateConversationSummary(ctx, actor, convID, req.Instructions)
		if err != nil {
			h.summaryError(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]string{"summary": summary}})
	case "apply":
		target, err := h.svc.ApplyConversationSummaryWithField(ctx, actor, h.canManageProject(u), convID, req.SummaryTarget, req.Summary, req.SummaryField)
		if err != nil {
			h.summaryError(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": target})
	default:
		h.error(w, http.StatusBadRequest, "action 必须为 generate 或 apply")
	}
}

func (h *Handler) summaryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrSummaryConversation), errors.Is(err, service.ErrListNotFound), errors.Is(err, feishu.ErrThreadDeleted):
		h.error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrListNotEditable), errors.Is(err, service.ErrCellForbidden):
		h.error(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrSummaryText), errors.Is(err, service.ErrSummaryTarget),
		errors.Is(err, service.ErrSummaryEmpty), errors.Is(err, service.ErrSummaryField),
		errors.Is(err, service.ErrSummaryOffline), errors.Is(err, service.ErrAINotConfigured):
		h.error(w, http.StatusBadRequest, err.Error())
	default:
		h.serviceError(w, http.StatusBadGateway, "会话总结处理失败: ", err)
	}
}
