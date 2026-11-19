package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func TestMemoryRoutesUseAuthenticatedActorAndProject(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := h.assumeUser
	member, err := h.svc.UpsertWorkbenchUser("ou_test_memory_route", "Member", model.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	p := h.svc.GetProject("default")
	p.MemberIDs = []string{member.OpenID}
	if err := h.svc.SaveProject(service.ActorFromUser(admin), p); err != nil {
		t.Fatal(err)
	}
	second := &model.Project{Name: "Other", GroupChatID: "oc_memory_api_other", MemberIDs: p.MemberIDs}
	if err := h.svc.SaveProject(service.ActorFromUser(admin), second); err != nil {
		t.Fatal(err)
	}
	passedActor := ""
	passedProject := ""
	h.svc.ConfigureMemory(knowledgetest.SearchFunc(func(_ context.Context, project, user string, _ knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
		passedActor, passedProject = user, project
		return knowledge.Result{Coverage: knowledge.CoverageComplete}, nil
	}), func(context.Context, string, string, string) (bool, error) { return true, nil })

	request := func(user *model.WorkbenchUser, project, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		h.assumeUser = user
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Workbench-Project", project)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		if want == http.StatusOK && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("memory response can be cached: %+v", w.Header())
		}
		return w
	}

	request(nil, "", http.MethodGet, "/api/memory/personal", "", http.StatusUnauthorized)
	w := request(member, "default", http.MethodPost, "/api/memory/personal", `{"kind":"draft","text":"Sample private draft"}`, http.StatusOK)
	var result struct {
		Data service.PersonalMemory `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Data.ID == "" {
		t.Fatalf("personal create response: %s %v", w.Body, err)
	}
	for _, w := range []*httptest.ResponseRecorder{
		request(admin, "default", http.MethodGet, "/api/memory/personal", "", http.StatusOK),
		request(member, second.ID, http.MethodGet, "/api/memory/personal", "", http.StatusOK),
	} {
		if strings.Contains(w.Body.String(), "Sample private draft") {
			t.Fatalf("personal draft leaked: %s", w.Body)
		}
	}

	request(admin, "default", http.MethodDelete, "/api/memory/personal/"+result.Data.ID, `{"version":1}`, http.StatusNotFound)
	request(member, "default", http.MethodDelete, "/api/memory/personal/"+result.Data.ID, `{"version":1}`, http.StatusOK)
	request(member, "default", http.MethodPost, "/api/memory/reuse/insights", `{"query":"resolution"}`, http.StatusForbidden)
	request(member, "default", http.MethodPost, "/api/memory/reuse/config-center", `{"query":"resolution","open_id":"impersonate"}`, http.StatusBadRequest)
	request(member, second.ID, http.MethodPost, "/api/memory/reuse/config-center", `{"query":"resolution"}`, http.StatusOK)
	if passedActor != member.OpenID || passedProject != second.ID {
		t.Fatalf("gateway identity mismatch: %q %q", passedActor, passedProject)
	}
	request(member, "default", http.MethodGet, "/api/memory/audit", "", http.StatusForbidden)
	request(admin, "default", http.MethodPut, "/api/memory/reuse/insights", `{}`, http.StatusMethodNotAllowed)
}
