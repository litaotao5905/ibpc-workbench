package api

import (
	"encoding/json"
	"net/http"

	"ibpc-workbench/feishu"
	"ibpc-workbench/service"
)

func (h *Handler) handleWorkspaceResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	var req struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	node, err := h.svc.ResolveWorkspaceLink(service.ActorFromUser(userFrom(r)), req.URL, req.Name)
	if err != nil {
		if feishu.IsMissingScopeError(err) {
			h.json(w, http.StatusOK, map[string]any{"code": 1, "msg": "飞书授权缺少所需的云盘或知识库权限，请重新授权后再试", "need_scope": true})
			return
		}
		h.serviceError(w, http.StatusBadRequest, "", err)
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": node})
}
