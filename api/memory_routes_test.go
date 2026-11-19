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
	allowCitation := true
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
		return knowledgetest.SearchFunc(func(_ context.Context, project, user string, scope knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
			if project != wantProject {
				t.Errorf("gateway for %q received project %q", wantProject, project)
				return knowledge.Result{}, knowledge.ErrAccessDenied
			}
			passedActor, passedProject = user, project
			if allowCitation && project == "default" && len(scope.SourceIDs) == 1 && scope.SourceIDs[0] == "wiki_fixture" {
				return knowledge.Result{Coverage: knowledge.CoverageComplete, Hits: []knowledge.Chunk{{
					Evidence: knowledge.Evidence{
						Source:   knowledge.Source{ProjectID: project, OpenID: user, SourceID: "wiki_fixture", Type: "wiki"},
						RecordID: "wiki_fixture", URL: "https://team.feishu.cn/wiki/wiki_fixture", Version: knowledge.Version{Digest: "version1"},
					},
					Fields: map[string]string{"text": "Reviewed notes"},
				}}}, nil
			}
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
	w = request(member, "default", http.MethodPost, "/api/memory/project", `{"kind":"decision","sources":[{"kind":"wiki","source_id":"wiki_fixture"}]}`, http.StatusOK)
	var proposed struct {
		Data service.ProjectMemory `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &proposed); err != nil || proposed.Data.ID == "" {
		t.Fatalf("proposal response: %s %v", w.Body, err)
	}
	sourcePath := "/api/memory/project/" + proposed.Data.ID + "/sources"
	w = request(member, "default", http.MethodGet, sourcePath, "", http.StatusOK)
	if !strings.Contains(w.Body.String(), "https://team.feishu.cn/wiki/wiki_fixture") || strings.Contains(w.Body.String(), "Reviewed notes") {
		t.Fatalf("citation response: %s", w.Body)
	}
	request(member, second.ID, http.MethodGet, sourcePath, "", http.StatusNotFound)
	allowCitation = false
	request(member, "default", http.MethodGet, sourcePath, "", http.StatusNotFound)
}

func TestMemoryReuseRoutesRejectMissingFeishuOAuth(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	h.svc.ConfigureProjectMemory(func(project *service.WorkbenchService) knowledge.Searcher {
		return project.NewMemoryKnowledgeSearcher()
	}, service.ConservativeMemoryContentScreen)
	for _, path := range []string{"/api/memory/reuse/insights", "/api/memory/reuse/config-center"} {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"query":"标准文档模板"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), service.ErrMemoryOAuth.Error()) ||
			strings.Contains(w.Body.String(), "trusted") || strings.Contains(w.Body.String(), "partial") {
			t.Fatalf("%s did not reject absent personal OAuth: %d %s", path, w.Code, w.Body.String())
		}
	}
}
