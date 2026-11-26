package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/service"
)

func (h *Handler) handleCommChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && !(r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/resources/")) {
		h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
	pid := "default"
	if h.project != nil {
		pid = h.project.ID
	}
	openID := userFrom(r).OpenID
	if r.URL.Path == "/api/comm-chats" {
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": h.svc.ListCommChats(pid, openID, h.checkChatMember)})
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/comm-chats/"), "/")
	if (len(parts) != 2 && (len(parts) != 5 || parts[3] != "resources")) || parts[1] != "messages" {
		h.error(w, http.StatusNotFound, "沟通群接口不存在")
		return
	}
	chatID := parts[0]
	if err := h.svc.RequireCommChat(pid, openID, chatID, h.checkChatMember); err != nil {
		switch {
		case errors.Is(err, service.ErrCommChatNotFound):
			h.error(w, http.StatusNotFound, err.Error())
		case errors.Is(err, service.ErrNotChatMember):
			h.error(w, http.StatusForbidden, "当前账号不在该飞书沟通群")
		default:
			h.error(w, http.StatusServiceUnavailable, "暂时无法核实飞书群成员身份，请重新授权或稍后重试")
		}
		return
	}

	q := r.URL.Query()
	if len(parts) == 2 {
		page, err := h.svc.CommChatMessages(chatID, q.Get("cursor"), q.Get("files_only") == "1", q.Get("refresh") == "1")
		if err != nil {
			h.serviceError(w, http.StatusBadGateway, "读取沟通群消息失败：", err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": page})
		return
	}
	res, err := h.svc.CommChatResource(chatID, parts[2], parts[4], q.Get("type"))
	if err != nil {
		switch {
		case errors.Is(err, service.ErrResourceBadRequest):
			h.error(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, service.ErrResourceNotFound):
			h.error(w, http.StatusNotFound, "资源不存在或不属于该沟通群")
		case errors.Is(err, feishu.ErrResourceTooLarge):
			h.error(w, http.StatusRequestEntityTooLarge, "资源超过 20 MB 上限")
		default:
			h.serviceError(w, http.StatusBadGateway, "下载沟通群资源失败：", err)
		}
		return
	}
	serveFileResource(w, r, res, sanitizeDownloadName(q.Get("name"), "文件"))
}
