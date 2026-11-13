package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"ibpc-workbench/service"
)

func (h *Handler) handleNewListRecord(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Fields      map[string]string `json:"fields"`
		ClientToken string            `json:"client_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	record, err := h.svc.CreateListRecord(id, req.ClientToken, req.Fields)
	if err != nil {
		h.listRecordError(w, err)
		return
	}
	h.json(w, http.StatusCreated, map[string]any{"code": 0, "msg": "条目已创建并同步飞书", "data": map[string]any{"record": record}})
}

func (h *Handler) handleListAIAssist(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
	defer cancel()
	fields, err := h.svc.AssistListRecord(ctx, id, req.Text)
	if err != nil {
		h.listRecordError(w, err)
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"fields": fields}})
}

func (h *Handler) listRecordError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrListNotFound):
		h.error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrListNotEditable):
		h.error(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrListRecordInput), errors.Is(err, service.ErrListRecordOffline), errors.Is(err, service.ErrAINotConfigured):
		h.error(w, http.StatusBadRequest, err.Error())
	default:
		h.serviceError(w, http.StatusBadGateway, "", err)
	}
}
