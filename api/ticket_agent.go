package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"ibpc-workbench/service"
)

func (h *Handler) handleTicketAgent(w http.ResponseWriter, r *http.Request, listID string) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Cookie")
	w.Header().Add("Vary", "X-Workbench-Project")
	u := userFrom(r)
	if u == nil {
		h.loginRequired(w)
		return
	}
	var res service.TicketAgentResponse
	var err error
	switch r.Method {
	case http.MethodGet:
		res, err = h.svc.GetTicketTurn(u, listID, r.URL.Query().Get("draft_id"), r.URL.Query().Get("client_turn_id"))
	case http.MethodPost:
		var req *service.TicketAgentRequest
		files, readErr := readListAttachments(w, r)
		if readErr == nil {
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
				readErr = json.Unmarshal([]byte(r.FormValue("payload")), &req)
			} else {
				dec := json.NewDecoder(r.Body)
				readErr = dec.Decode(&req)
				if readErr == nil && dec.Decode(new(json.RawMessage)) != io.EOF {
					readErr = errors.New("请求只允许一个 JSON 对象")
				}
			}
		}
		if readErr != nil || req == nil {
			h.error(w, http.StatusBadRequest, "提单请求或附件格式无效")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
		defer cancel()
		res, err = h.svc.RunTicketTurn(ctx, u, listID, *req, files)
	default:
		w.Header().Set("Allow", "GET, POST")
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	switch {
	case err == nil && r.Method == http.MethodPost && res.TurnStatus == service.TicketTurnPending:
		h.json(w, http.StatusAccepted, map[string]any{"code": 0, "data": res})
	case err == nil:
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": res})
	case errors.Is(err, service.ErrTicketDraftConflict):
		h.json(w, http.StatusConflict, map[string]any{"code": 409, "msg": err.Error(), "data": res})
	case errors.Is(err, service.ErrTicketTurnIDReused):
		h.error(w, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrTicketDraftNotFound):
		h.error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrTicketAccess):
		h.error(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrViewerAuthRequired), errors.Is(err, service.ErrViewerDataUnavailable), errors.Is(err, service.ErrViewerSyncBusy):
		h.viewerScopeError(w, err)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		h.error(w, http.StatusGatewayTimeout, "提单请求超时，请恢复草稿后重试")
	case errors.Is(err, service.ErrListRecordInput), errors.Is(err, service.ErrListNotFound), errors.Is(err, service.ErrListNotEditable):
		h.listRecordError(w, err)
	default:
		h.error(w, http.StatusInternalServerError, "暂时无法读取或保存提单草稿")
	}
}
