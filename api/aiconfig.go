package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"ibpc-workbench/service"
)

// handleAIConfig GET 脱敏配置 / PUT 保存（均管理员）
func (h *Handler) handleAIConfig(w http.ResponseWriter, r *http.Request) {
	u, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": h.svc.GetAIConfigView()})
	case http.MethodPut:
		var in service.AIConfigInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		v, err := h.svc.SaveAIConfig(service.ActorFromUser(u), in)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已保存", "data": v})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleAIConfigTest POST 测试连接（管理员）；请求体可带未保存的配置，为空则用已保存配置
func (h *Handler) handleAIConfigTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var in *service.AIConfigInput
	if s := strings.TrimSpace(string(raw)); s != "" && s != "{}" {
		in = &service.AIConfigInput{}
		if err := json.Unmarshal(raw, in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
	}
	res := h.svc.TestAIConfig(r.Context(), in)
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": res})
}
