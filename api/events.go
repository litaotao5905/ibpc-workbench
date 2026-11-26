package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"ibpc-workbench/service"
)

func (h *Handler) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		h.error(w, http.StatusMethodNotAllowed, "请求方法不受支持")
		return
	}
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	events, unsubscribe := h.svc.SubscribeEvents()
	defer unsubscribe()
	write := func(frame string) error {
		// 连接可长期空闲，单次写入仍限制耗时，避免慢客户端阻塞退出。
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		if _, err := fmt.Fprint(w, frame); err != nil {
			return err
		}
		return controller.Flush()
	}
	writeStatus := func() error {
		return write(fmt.Sprintf("event: status\ndata: {\"ready\":%t}\n\n", h.svc.EventWSReady()))
	}
	if err := writeStatus(); err != nil {
		return
	}
	openID := userFrom(r).OpenID
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if user, ok := h.authenticate(r); !ok || user.OpenID != openID {
				return
			}
			if err := write(": keepalive\n\n"); err != nil {
				return
			}
		case event, ok := <-events:
			if !ok {
				return
			}
			if event.Type == "status" {
				if err := writeStatus(); err != nil {
					return
				}
				continue
			}
			// 群成员校验只在本连接执行，广播和事件接收均无需等待。
			user, ok := h.authenticate(r)
			if !ok || user.OpenID != openID {
				return
			}
			if !service.CanAccessProject(h.svc.GetProject(event.ProjectID), user) {
				continue
			}
			project, _, err := h.svc.ProjectService(event.ProjectID)
			if err != nil {
				continue
			}
			if !project.ViewerScopeMockMode() {
				check := h.checkChatMember
				if check == nil {
					check = project.RequireChatMember
				}
				if event.ConvID != "" && project.ConversationUnavailable(event.ConvID, openID) {
					continue
				}
				if err := check(openID, event.ChatID); err != nil {
					continue
				}
			}
			data, err := json.Marshal(event)
			if err != nil {
				continue
			}
			if err := write(fmt.Sprintf("event: %s\ndata: %s\n\n", event.Type, data)); err != nil {
				return
			}
		}
	}
}
