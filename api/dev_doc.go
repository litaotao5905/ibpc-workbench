package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/service"
)

func (h *Handler) handleSaveDevDoc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		URL     string `json:"url"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
	actor := service.ActorFromUser(userFrom(r))
	updated, err := h.svc.SaveDevDoc(actor, req.URL, req.Confirm)
	switch {
	case errors.Is(err, service.ErrDevDocConfirmation), errors.Is(err, feishu.ErrDevDocURL):
		h.error(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, feishu.ErrDevDocPermission):
		h.json(w, http.StatusForbidden, map[string]any{"code": 1, "msg": err.Error(), "need_dev_doc_scope": true})
	case errors.Is(err, feishu.ErrDevDocNotPrivate):
		h.error(w, http.StatusForbidden, err.Error())
	case err != nil:
		h.serviceError(w, http.StatusBadGateway, "保存私密云文档失败：", err)
	default:
		msg := "已生成私密云文档"
		if updated {
			msg = "已更新私密云文档"
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": msg, "data": h.devDocInfo(r)})
	}
}
