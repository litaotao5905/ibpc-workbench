package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func TestQueryPlanUsesServerProjectAndRejectsClientProject(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := h.assumeUser
	member, err := h.svc.UpsertWorkbenchUser("ou_query_plan", "Member", model.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	p := h.svc.GetProject("default")
	p.MemberIDs = append(p.MemberIDs, member.OpenID)
	if err := h.svc.SaveProject(service.ActorFromUser(admin), p); err != nil {
		t.Fatal(err)
	}
	call := func(user *model.WorkbenchUser, project, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		h.assumeUser = user
		req := httptest.NewRequest(http.MethodPost, "/api/ai/query/plan", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if project != "" {
			req.Header.Set("X-Workbench-Project", project)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
		}
		return w
	}
	call(nil, "", `{"question":"列出未验收问题"}`, http.StatusUnauthorized)
	denied := call(member, "default", `{"question":"列出未验收问题","project_id":"other"}`, http.StatusBadRequest)
	if strings.Contains(denied.Body.String(), "other") && strings.Contains(denied.Body.String(), `"project_id":"other"`) {
		t.Fatalf("client project id was accepted: %s", denied.Body)
	}
	ok := call(member, "default", `{"question":"列出第三轮已经开发完成但尚未验收的问题，并按负责人统计数量。"}`, http.StatusOK)
	body := ok.Body.String()
	if !strings.Contains(body, `"route":"structured"`) || !strings.Contains(body, `"project_id":"default"`) || !strings.Contains(body, `"metric":"developed_not_accepted"`) {
		t.Fatalf("plan: %s", body)
	}
	if ok.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("query plan can be cached: %s", ok.Header().Get("Cache-Control"))
	}
}
