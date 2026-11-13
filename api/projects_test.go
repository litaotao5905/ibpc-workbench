package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestProjectAPI(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.NewStore(tmpDir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	cfg := &config.AppConfig{}
	cfg.Server.DataDir = tmpDir
	svc := service.NewWorkbenchService(cfg, store)
	handler := NewHandler(cfg, svc)

	// 1. GET /api/projects 默认包含 default 项目
	req := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	rr := httptest.NewRecorder()
	handler.handleProjects(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/projects expected 200, got %d", rr.Code)
	}
	var res struct {
		Code int             `json:"code"`
		Data []model.Project `json:"data"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(res.Data) == 0 || res.Data[0].ID != "default" {
		t.Fatalf("expected default project, got %+v", res.Data)
	}

	// 2. 添加全局 link
	linkBody, _ := json.Marshal(map[string]interface{}{
		"project_id": "default",
		"link": model.WorkspaceLink{
			Source: "drive",
			Token:  "folder_token_123",
			Name:   "默认项目资料库",
			Kind:   "folder",
		},
	})
	reqAdd := httptest.NewRequest(http.MethodPost, "/api/projects/global-links", bytes.NewReader(linkBody))
	user := &model.WorkbenchUser{OpenID: "ou_test_admin", Role: model.RoleAdmin}
	reqAdd = reqAdd.WithContext(withUser(reqAdd.Context(), user))
	rrAdd := httptest.NewRecorder()
	handler.handleProjectGlobalLinkAdd(rrAdd, reqAdd)
	if rrAdd.Code != http.StatusOK {
		t.Fatalf("add global link expected 200, got %d", rrAdd.Code)
	}

	// 3. 验证通过 handleWorkspaceLinks 带 project_id 可以合并取回
	reqWS := httptest.NewRequest(http.MethodGet, "/api/workspace/links?scope=global&project_id=default", nil)
	reqWS = reqWS.WithContext(withUser(reqWS.Context(), user))
	rrWS := httptest.NewRecorder()
	handler.handleWorkspaceLinks(rrWS, reqWS)
	if rrWS.Code != http.StatusOK {
		t.Fatalf("GET workspace links expected 200, got %d", rrWS.Code)
	}
	var resWS struct {
		Code int                   `json:"code"`
		Data []model.WorkspaceLink `json:"data"`
	}
	_ = json.NewDecoder(rrWS.Body).Decode(&resWS)
	if len(resWS.Data) != 1 || resWS.Data[0].Token != "folder_token_123" {
		t.Fatalf("expected merged global link, got %+v", resWS.Data)
	}
}

func TestProjectScopesAccountsProfilesAndBusinessData(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	manager := memberCookie(t, h, testMemberOne, "项目管理员")
	other := memberCookie(t, h, testMemberTwo, "默认项目成员")
	created := do(mux, http.MethodPost, "/api/projects",
		`{"name":"项目甲","admin_ids":["`+testMemberOne+`"],"server_host":"public.example","repo_url":"https://git.example/p1"}`, admin)
	id, _ := getPath(t, created, "data", "id").(string)
	if created.Code != http.StatusOK || id == "" {
		t.Fatalf("create project: %d %s", created.Code, created.Body.String())
	}
	if got := do(mux, http.MethodGet, "/api/projects", "", other); bytes.Contains(got.Body.Bytes(), []byte(id)) {
		t.Fatalf("project not assigned to the user: %s", got.Body.String())
	}
	projectRequest := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("X-Workbench-Project", id)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if w := projectRequest(http.MethodGet, "/api/tasks", "", other); w.Code != http.StatusNotFound {
		t.Fatalf("other project user accessed cache: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/system-config", "/api/ai-config", "/api/admin/users"} {
		if w := projectRequest(http.MethodGet, path, "", manager); w.Code != http.StatusForbidden {
			t.Fatalf("project manager accessed %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := projectRequest(http.MethodPut, "/api/project-config",
		`{"bitable":{"enabled":false,"app_token":"base123","table_id":"tblProject","field_mapping":{"status":"阶段"}}}`, manager); w.Code != http.StatusOK {
		t.Fatalf("save project data source: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(http.MethodGet, "/api/lists", "", manager); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"table_id":"tblProject"`)) ||
		!bytes.Contains(w.Body.Bytes(), []byte(`"kind":"development"`)) {
		t.Fatalf("registered project data source: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/lists", "", manager); bytes.Contains(w.Body.Bytes(), []byte("tblProject")) {
		t.Fatalf("project data source visible in default: %s", w.Body.String())
	}
	if w := do(mux, http.MethodPut, "/api/personal-config", `{"server":{"host":"default.local","ssh_key":"global-key"}}`, manager); w.Code != http.StatusOK {
		t.Fatalf("save personal defaults: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(http.MethodPut, "/api/project-profile",
		`{"developer_name":"甲项目开发者","server":{"host":"override.local","ssh_key":"project-key"},"repos":[{"repo_url":"https://git.example/proj","token":"project-token"}]}`, manager); w.Code != http.StatusOK ||
		bytes.Contains(w.Body.Bytes(), []byte("project-key")) || bytes.Contains(w.Body.Bytes(), []byte("project-token")) {
		t.Fatalf("save project override with masking: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(http.MethodGet, "/api/config", "", manager); getPath(t, w, "data", "developer", "server", "host") != "override.local" ||
		getPath(t, w, "data", "developer", "developer_name") != "甲项目开发者" || getPath(t, w, "data", "feishu", "app_secret") != "" {
		t.Fatalf("project effective configuration: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/config", "", manager); getPath(t, w, "data", "developer", "server", "host") != "default.local" ||
		bytes.Contains(w.Body.Bytes(), []byte("project-token")) {
		t.Fatalf("personal defaults leaked or overridden: %s", w.Body.String())
	}
	if w := projectRequest(http.MethodPost, "/api/tasks-dispatch", `{"conversation_title":"仅项目甲的会话","initial_prompt":"hello","attach_dev_profile":false}`, manager); w.Code != http.StatusOK {
		t.Fatalf("create project conversation: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(http.MethodGet, "/api/conversations", "", manager); !bytes.Contains(w.Body.Bytes(), []byte("仅项目甲的会话")) {
		t.Fatalf("project conversation missing: %s", w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/conversations", "", manager); bytes.Contains(w.Body.Bytes(), []byte("仅项目甲的会话")) {
		t.Fatalf("project conversation leaked into default: %s", w.Body.String())
	}
}
