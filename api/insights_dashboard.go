package api

import (
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"net/http"
	"time"
)

// handleInsightDashboard provides a non-AI, instant visual baseline over only
// the current authenticated user's Feishu-authorized project snapshots.
// It never includes record bodies, messages, credentials, or another project.
func (h *Handler) handleInsightDashboard(w http.ResponseWriter, r *http.Request) {
	u, p, ok := h.insightGuard(w, r, false)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	ds, err := h.svc.BuildInsightDatasetForViewer(u.OpenID, u.Role == model.RoleAdmin)
	if err != nil {
		h.viewerScopeError(w, err)
		return
	}
	type list struct {
		ID             string         `json:"id"`
		Name           string         `json:"name"`
		Total          int            `json:"total"`
		Completed      int            `json:"completed"`
		Overdue        int            `json:"overdue"`
		Rate           float64        `json:"completion_rate_pct"`
		StatusField    string         `json:"status_field,omitempty"`
		Statuses       map[string]int `json:"statuses"`
		AssigneeCounts map[string]int `json:"assignee_counts"`
		PriorityCounts map[string]int `json:"priority_counts"`
		StaleCount     int            `json:"stale_count"`
		MyOpenCount    int            `json:"my_open_count"`
		MyTotalCount   int            `json:"my_total_count"`
		SyncedAt       time.Time      `json:"synced_at"`
		Warning        string         `json:"warning,omitempty"`
	}
	lists := make([]list, 0, len(ds.Lists))
	for _, l := range ds.Lists {
		lists = append(lists, list{
			ID: l.ID, Name: l.Name, Total: l.Total, Completed: l.Completed, Overdue: l.Overdue,
			Rate: l.CompletionRate, StatusField: l.StatusField, Statuses: l.Statuses,
			AssigneeCounts: l.AssigneeCounts, PriorityCounts: l.PriorityCounts, StaleCount: l.StaleCount,
			MyOpenCount: l.MyOpenCount, MyTotalCount: l.MyTotalCount,
			SyncedAt: l.SyncedAt, Warning: l.SyncError,
		})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{
		"project_name": ds.ProjectName, "generated_at": ds.GeneratedAt,
		"default_lens": service.InsightDefaultLens(p, u), "project_role": service.ProjectMemberRole(p, u.OpenID), "viewer_name": ds.ViewerName,
		"lists": lists, "warnings": ds.Warnings,
	}})
}
