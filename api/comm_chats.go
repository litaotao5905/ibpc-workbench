package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func commAuthError(err error) bool {
	return errors.Is(err, service.ErrViewerAuthRequired) || isUserAuthError(err) || feishu.IsMissingScopeError(err)
}

func (h *Handler) writeCommErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrCommChatNotFound):
		h.error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrViewerAuthRequired):
		h.json(w, http.StatusUnauthorized, authErrorBody(errors.New("请先完成飞书个人授权，再读取沟通群")))
	case commAuthError(err):
		h.serviceError(w, http.StatusBadGateway, "", err)
	case errors.Is(err, service.ErrNotChatMember):
		h.error(w, http.StatusForbidden, "当前账号不在该飞书沟通群")
	case errors.Is(err, service.ErrCommChatCollab), errors.Is(err, service.ErrCommChatID):
		h.error(w, http.StatusBadRequest, err.Error())
	default:
		h.error(w, http.StatusServiceUnavailable, "暂时无法核实飞书群成员身份，请重新授权或稍后重试")
	}
}

func (h *Handler) handleCommChats(w http.ResponseWriter, r *http.Request) {
	reading := r.Method == http.MethodGet || (r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/resources/"))
	writingList := r.Method == http.MethodPut && r.URL.Path == "/api/comm-chats"
	markingRead := r.Method == http.MethodPost && strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/read")
	if !reading && !writingList && !markingRead {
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
		switch r.Method {
		case http.MethodGet:
			chats, err := h.svc.ListCommChats(pid, openID, h.checkChatMember)
			if err != nil {
				h.writeCommErr(w, err)
				return
			}
			syncMode := r.URL.Query().Get("sync")
			if syncMode != "" {
				for i := range chats {
					chat := &chats[i]
					if chat.InChat && r.Context().Err() == nil {
						if err := h.svc.RefreshCommChat(chat.ChatID, syncMode == "force", openID); err == nil {
							chat.Unread = h.svc.CommChatUnread(pid, openID, chat.ChatID)
						} else if commAuthError(err) {
							h.writeCommErr(w, err)
							return
						}
					}
				}
			}
			h.json(w, http.StatusOK, map[string]any{"code": 0, "data": chats, "defaults": h.svc.CommChatDefaults(pid)})
		case http.MethodPut:
			var body struct {
				Chats []model.CommChat `json:"chats"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				h.error(w, http.StatusBadRequest, "参数解析失败")
				return
			}
			chats, err := h.svc.SaveUserCommChats(pid, openID, body.Chats, h.checkChatMember)
			if err != nil {
				h.writeCommErr(w, err)
				return
			}
			h.json(w, http.StatusOK, map[string]any{"code": 0, "data": chats})
		default:
			h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
		}
		return
	}
	if r.URL.Path == "/api/comm-chats/candidates" {
		if r.Method != http.MethodGet {
			h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
			return
		}
		chats, err := h.svc.ListCommCandidates(openID, strings.TrimSpace(r.URL.Query().Get("q")))
		if err != nil {
			h.writeCommErr(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": chats})
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/comm-chats/"), "/")
	if len(parts) == 2 && parts[1] == "read" {
		if r.Method != http.MethodPost {
			h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
			return
		}
		var body struct {
			MessageID string `json:"message_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		unread, err := h.svc.MarkCommChatRead(pid, openID, parts[0], body.MessageID, h.checkChatMember)
		if err != nil {
			h.writeCommErr(w, err)
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"unread": unread}})
		return
	}
	if (len(parts) != 2 && (len(parts) != 5 || parts[3] != "resources")) || parts[1] != "messages" {
		h.error(w, http.StatusNotFound, "沟通群接口不存在")
		return
	}
	chatID := parts[0]
	if err := h.svc.RequireCommChat(pid, openID, chatID, h.checkChatMember); err != nil {
		h.writeCommErr(w, err)
		return
	}

	q := r.URL.Query()
	if len(parts) == 2 {
		page, err := h.svc.CommChatMessages(chatID, q.Get("cursor"), q.Get("files_only") == "1", q.Get("refresh") == "1", openID)
		if err != nil {
			if commAuthError(err) {
				h.writeCommErr(w, err)
			} else {
				h.serviceError(w, http.StatusBadGateway, "读取沟通群消息失败：", err)
			}
			return
		}
		page.Unread = h.svc.CommChatUnread(pid, openID, chatID)
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": page})
		return
	}
	res, err := h.svc.CommChatResource(chatID, parts[2], parts[4], q.Get("type"), openID)
	if err != nil {
		switch {
		case commAuthError(err):
			h.writeCommErr(w, err)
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
