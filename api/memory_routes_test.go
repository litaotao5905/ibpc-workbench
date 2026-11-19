package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	request(member, "default", http.MethodGet, "/api/memory/project", "", http.StatusServiceUnavailable)
	request(member, "default", http.MethodGet, "/api/memory/personal", "", http.StatusServiceUnavailable)
	request(member, "default", http.MethodPost, "/api/memory/personal", `{"kind":"draft","text":"Sample private draft"}`, http.StatusServiceUnavailable)
	request(member, "default", http.MethodPost, "/api/memory/reuse/config-center", `{}`, http.StatusServiceUnavailable)
	screen := func(context.Context, string, string, string) (bool, error) { return true, nil }
	h.svc.ConfigureMemory(nil, screen)
	request(member, "default", http.MethodGet, "/api/memory/personal", "", http.StatusServiceUnavailable)
	bound := map[*service.WorkbenchService]int{}
	secondService, _, err := h.svc.ProjectService(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	factory := func(svc *service.WorkbenchService) knowledge.Searcher {
		bound[svc]++
		wantProject := "default"
		if svc == secondService {
			wantProject = second.ID
		}
		return knowledgetest.SearchFunc(func(_ context.Context, project, user string, _ knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
			if project != wantProject {
				t.Errorf("gateway for %q received project %q", wantProject, project)
				return knowledge.Result{}, knowledge.ErrAccessDenied
			}
			passedActor, passedProject = user, project
			return knowledge.Result{Coverage: knowledge.CoverageComplete}, nil
		})
	}
	h.svc.ConfigureProjectMemory(factory, nil)
	request(member, "default", http.MethodGet, "/api/memory/personal", "", http.StatusServiceUnavailable)
	if len(bound) != 0 {
		t.Fatalf("gateway initialized with no content classifier: %+v", bound)
	}
	h.svc.ConfigureProjectMemory(factory, screen)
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
	request(member, "default", http.MethodPost, "/api/memory/reuse/config-center", `{"query":"resolution"}`, http.StatusOK)
	if passedProject != "default" || len(bound) != 2 || bound[h.svc] != 1 || bound[secondService] != 1 {
		t.Fatalf("expected one gateway per project: %+v, last project %q", bound, passedProject)
	}
	request(member, "default", http.MethodGet, "/api/memory/audit", "", http.StatusForbidden)
	request(admin, "default", http.MethodPut, "/api/memory/reuse/insights", `{}`, http.StatusMethodNotAllowed)
}

func TestMemoryRequestReturnsJSONOnSearchDeadline(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	h.svc.ConfigureMemory(knowledgetest.SearchFunc(func(_ context.Context, _, _ string, _ knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
		close(started)
		<-release
		return knowledge.Result{}, knowledge.ErrAccessDenied
	}), func(context.Context, string, string, string) (bool, error) { return true, nil })

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/memory/reuse/config-center", strings.NewReader(`{"source_types":["list"]}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(w, req)
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("request exited before the search began: %d %s", w.Code, w.Body)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request deadline did not return while remote search was blocked")
	}
	if w.Code != http.StatusServiceUnavailable || !json.Valid(w.Body.Bytes()) ||
		w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("expected a private JSON timeout response: %d %v %s", w.Code, w.Header(), w.Body)
	}
}
