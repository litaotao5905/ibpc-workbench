package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ibpc-workbench/service"
)

func (h *Handler) handleProxyConfig(w http.ResponseWriter, r *http.Request) {
	u, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]any{"code": 0, "data": h.svc.GetProxyConfigView()})
	case http.MethodPut:
		var in service.ProxyConfigInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		view, err := h.svc.SaveProxyConfig(service.ActorFromUser(u), in)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": "已保存", "data": view})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleProxyConfigTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var body struct {
		Config    *service.ProxyConfigInput `json:"config"`
		TargetURL string                    `json:"target_url"`
		Enabled   *bool                     `json:"enabled"`
		Scope     *string                   `json:"scope"`
		ProxyURL  *string                   `json:"proxy_url"`
		NoProxy   *string                   `json:"no_proxy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	// Accept both a nested config and the same flat fields used by PUT.
	if body.Config == nil && (body.Enabled != nil || body.Scope != nil || body.ProxyURL != nil || body.NoProxy != nil) {
		in := service.ProxyConfigInput{}
		if body.Enabled != nil {
			in.Enabled = *body.Enabled
		}
		if body.Scope != nil {
			in.Scope = *body.Scope
		}
		if body.ProxyURL != nil {
			in.ProxyURL = *body.ProxyURL
		}
		if body.NoProxy != nil {
			in.NoProxy = *body.NoProxy
		}
		body.Config = &in
	}
	result := h.svc.TestProxyConfig(r.Context(), body.Config, body.TargetURL)
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": result})
}
