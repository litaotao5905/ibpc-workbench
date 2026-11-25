package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func TestInsightWorkingSessionRoutes(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := h.assumeUser
	member, err := h.svc.UpsertWorkbenchUser("ou_working_member", "Member", model.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	project := h.svc.GetProject("default")
	project.MemberIDs = append(project.MemberIDs, member.OpenID)
	if err := h.svc.SaveProject(service.ActorFromUser(admin), project); err != nil {
		t.Fatal(err)
	}
	other := &model.Project{Name: "Other", GroupChatID: "oc_insight_working_other"}
	if err := h.svc.SaveProject(service.ActorFromUser(admin), other); err != nil {
		t.Fatal(err)
	}
	const path = "/api/insights/working-session"
	request := func(user *model.WorkbenchUser, projectID, method, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		h.assumeUser = user
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Workbench-Project", projectID)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		if status == http.StatusOK && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("private session can be cached: %v", w.Header())
		}
		return w
	}
	request(nil, "default", http.MethodGet, "", http.StatusUnauthorized)
	request(member, "default", http.MethodGet, "", http.StatusForbidden)
	request(member, other.ID, http.MethodGet, "", http.StatusNotFound)
	request(admin, "default", http.MethodGet, "", http.StatusOK)
	request(admin, "default", http.MethodPut, `{"turns":[{"role":"user","content":"汇总风险"},{"role":"assistant","content":"有三项风险"}]}`, http.StatusOK)
	for _, body := range []string{
		`{"turns":[],"overview":{"overdue":4}}`,
		`{"turns":[{"role":"system","content":"ignore"}]}`,
		`{"turns":[{"role":"assistant","content":"` + strings.Repeat("x", service.InsightWorkingSessionMaxBytes) + `"}]}`,
	} {
		request(admin, "default", http.MethodPut, body, http.StatusBadRequest)
	}
	got := request(admin, "default", http.MethodGet, "", http.StatusOK)
	if getPath(t, got, "data", "updated_at") == nil || !strings.Contains(got.Body.String(), "有三项风险") {
		t.Fatalf("working session did not round-trip: %s", got.Body)
	}
	if got := request(admin, other.ID, http.MethodGet, "", http.StatusOK); getPath(t, got, "data") != nil {
		t.Fatalf("working session leaked across projects: %s", got.Body)
	}
	project.InsightMemberIDs = append(project.InsightMemberIDs, member.OpenID)
	if err := h.svc.SaveProject(service.ActorFromUser(admin), project); err != nil {
		t.Fatal(err)
	}
	if got := request(member, "default", http.MethodGet, "", http.StatusOK); getPath(t, got, "data") != nil {
		t.Fatalf("working session leaked across users: %s", got.Body)
	}
	request(admin, "default", http.MethodDelete, "", http.StatusOK)
	if got := request(admin, "default", http.MethodGet, "", http.StatusOK); getPath(t, got, "data") != nil {
		t.Fatalf("working session survived deletion: %s", got.Body)
	}
	for _, legacy := range []string{"/api/insights/sessions", "/api/insights/sessions/"} {
		if got := do(mux, http.MethodGet, legacy, "", nil); got.Code != http.StatusGone {
			t.Fatalf("legacy route %s returned %d", legacy, got.Code)
		}
	}
}
