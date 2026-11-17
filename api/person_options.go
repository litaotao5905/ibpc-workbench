package api

import (
	"net/http"
)

// handlePersonOptions GET /api/person-options?q= 搜索团队人员候选列表（供人员类型字段搜索与选择）。
func (h *Handler) handlePersonOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	q := r.URL.Query().Get("q")
	options := h.svc.ListPersonOptions(q)
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"options": options,
		},
	})
}
