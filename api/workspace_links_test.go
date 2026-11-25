package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func TestProjectWorkspaceLinksRouting(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberOne, "项目成员")
	outsider := memberCookie(t, h, testMemberTwo, "其他项目成员")
	actor := service.Actor{OpenID: model.SeedAdminOpenID}
	project := &model.Project{Name: "项目工作区路由", GroupChatID: "oc_workspace_routing", MemberIDs: []string{testMemberOne}}
	if err := h.svc.SaveProject(actor, project); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.AddProjectGlobalLink(actor, project.ID, model.WorkspaceLink{
		Name: "项目默认目录", Source: "drive", Kind: "folder", Token: "shared_folder",
	}); err != nil {
		t.Fatal(err)
	}
	// The no-header default project request also returns both sections.
	if err := h.svc.AddProjectGlobalLink(actor, "default", model.WorkspaceLink{
		Name: "默认项目目录", Source: "drive", Kind: "folder", Token: "default_folder",
	}); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, projectID, body string, cookie *http.Cookie, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		if projectID != "" {
			req.Header.Set("X-Workbench-Project", projectID)
		}
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != wantStatus {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body.String(), wantStatus)
		}
		return w
	}
	const base = "/api/workspace/links"
	const list = base + "?scope=project"
	const personal = list + "&include_global=0"
	add := request(http.MethodPost, base, project.ID,
		`{"scope":"project","link":{"name":"我的文档","source":"drive","kind":"file","token":"my_doc_token","is_global":true}}`, member, http.StatusOK)
	id := str(getPath(t, add, "data", "id"))
	if id == "" || getPath(t, add, "data", "is_global") == true {
		t.Fatalf("expected a personal link ID: %s", add.Body.String())
	}
	read := func(path, projectID string, cookie *http.Cookie) []model.WorkspaceLink {
		t.Helper()
		w := request(http.MethodGet, path, projectID, "", cookie, http.StatusOK)
		var res struct {
			Data []model.WorkspaceLink `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.Data
	}
	if got := read(list, project.ID, member); len(got) != 2 || !got[0].IsGlobal || got[1].ID != id || got[1].IsGlobal {
		t.Fatalf("expected merged default and personal links: %+v", got)
	}
	if got := read(personal+"&project_id="+project.ID, "", member); len(got) != 1 || got[0].ID != id {
		t.Fatalf("query project route with include_global=0: %+v", got)
	}
	if got := read(list+"&include_global=false", project.ID, member); len(got) != 1 || got[0].ID != id {
		t.Fatalf("include_global=false: %+v", got)
	}
	if got := read(base+"?scope=global", project.ID, member); len(got) != 1 || !got[0].IsGlobal {
		t.Fatalf("global-only scope: %+v", got)
	}
	if got := read(list, "", member); len(got) != 1 || got[0].Token != "default_folder" || !got[0].IsGlobal {
		t.Fatalf("default project scope: %+v", got)
	}
	if got := read(personal, project.ID, admin); len(got) != 0 {
		t.Fatalf("another user saw personal links: %+v", got)
	}
	request(http.MethodGet, list+"&project_id="+project.ID, "", "", outsider, http.StatusNotFound)
	request(http.MethodGet, list+"&project_id=default", project.ID, "", member, http.StatusNotFound)

	remove := `{"scope":"project","id":"` + id + `"}`
	request(http.MethodPost, base+"/remove", project.ID, remove, admin, http.StatusOK)
	if got := read(personal, project.ID, member); len(got) != 1 || got[0].ID != id {
		t.Fatalf("other user removed personal link: %+v", got)
	}
	request(http.MethodPost, base+"/remove?project_id="+project.ID, "", remove, member, http.StatusOK)
	if got := read(personal, project.ID, member); len(got) != 0 {
		t.Fatalf("personal link still present after remove: %+v", got)
	}
}
