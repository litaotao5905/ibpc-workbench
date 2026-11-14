package api

import (
	"encoding/json"
	"net/http"
	"time"
)

// Keep long tool-assisted requests active through reverse proxies. Only the final
// event carries the existing response envelope; progress never applies a proposal.
func ccStreamChat(w http.ResponseWriter, r *http.Request, interval time.Duration, generate func() (int, map[string]any)) {
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(event any) bool {
		if err := encoder.Encode(event); err != nil {
			return false
		}
		return controller.Flush() == nil
	}
	if !send(map[string]any{"type": "progress", "message": "正在读取配置并整理回复…"}) {
		return
	}
	type result struct {
		status   int
		response map[string]any
	}
	done := make(chan result, 1)
	go func() {
		// Recovery must stay inside this goroutine; net/http cannot recover its panic.
		defer func() {
			if recover() != nil {
				done <- result{http.StatusInternalServerError, map[string]any{"code": 1, "msg": "配置助手暂时无法完成请求，请重试"}}
			}
		}()
		status, response := generate()
		done <- result{status, response}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case out := <-done:
			send(map[string]any{"type": "result", "status": out.status, "response": out.response})
			return
		case <-ticker.C:
			if !send(map[string]any{"type": "heartbeat"}) {
				return
			}
		case <-r.Context().Done():
			send(map[string]any{"type": "result", "status": http.StatusGatewayTimeout, "response": map[string]any{"code": 1, "msg": "配置助手处理超时，请重试。配置仍需确认后才会生效。"}})
			return
		}
	}
}
