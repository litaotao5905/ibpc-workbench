package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
		`{"name":"项目甲","group_chat_id":"oc_project_a","group_name":"项目甲群","admin_ids":["`+testMemberOne+`"],"server_host":"public.example","repo_url":"https://git.example/p1"}`, admin)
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
	if w := projectRequest(http.MethodGet, "/api/config", "", manager); getPath(t, w, "data", "dev_environment_source") != "public" {
		t.Fatalf("public project profile source: %s", w.Body.String())
	}
	if w := projectRequest(http.MethodPut, "/api/project-profile", `{"server":{"host":"override.local"}}`, manager); w.Code != http.StatusOK {
		t.Fatalf("save project host override: %s", w.Body.String())
	}
	if w := projectRequest(http.MethodGet, "/api/config", "", manager); getPath(t, w, "data", "dev_environment_source") != "mixed" {
		t.Fatalf("mixed project profile source: %s", w.Body.String())
	}
	if w := projectRequest(http.MethodPut, "/api/project-profile",
		`{"developer_name":"甲项目开发者","server":{"host":"override.local","ssh_key":"project-key"},"repos":[{"repo_url":"https://git.example/proj","token":"project-token"}]}`, manager); w.Code != http.StatusOK ||
		bytes.Contains(w.Body.Bytes(), []byte("project-key")) || bytes.Contains(w.Body.Bytes(), []byte("project-token")) {
		t.Fatalf("save project override with masking: %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(http.MethodGet, "/api/config", "", manager); getPath(t, w, "data", "developer", "server", "host") != "override.local" ||
		getPath(t, w, "data", "developer", "developer_name") != "甲项目开发者" || getPath(t, w, "data", "dev_environment_source") != "personal" || getPath(t, w, "data", "feishu", "app_secret") != "" {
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

func TestProjectGroupChatBoundOnceAndUnique(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberTwo, "普通成员")
	if w := do(mux, http.MethodPost, "/api/projects", `{"name":"无群项目"}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("project without group chat must be rejected: %d %s", w.Code, w.Body.String())
	}
	created := do(mux, http.MethodPost, "/api/projects", `{"name":"项目乙","group_chat_id":"oc_b","group_name":"乙群"}`, admin)
	id, _ := getPath(t, created, "data", "id").(string)
	if created.Code != http.StatusOK || id == "" {
		t.Fatalf("create project: %d %s", created.Code, created.Body.String())
	}
	if w := do(mux, http.MethodPost, "/api/projects", `{"name":"项目丙","group_chat_id":"oc_b"}`, admin); w.Code != http.StatusBadRequest ||
		!bytes.Contains(w.Body.Bytes(), []byte("项目乙")) {
		t.Fatalf("one chat must belong to one project: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodPost, "/api/projects", `{"id":"`+id+`","name":"项目乙改名","group_chat_id":"oc_other","group_name":"别的群"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("update project: %d %s", w.Code, w.Body.String())
	}
	list := do(mux, http.MethodGet, "/api/projects", "", admin)
	if !bytes.Contains(list.Body.Bytes(), []byte(`"group_chat_id":"oc_b"`)) || bytes.Contains(list.Body.Bytes(), []byte("oc_other")) {
		t.Fatalf("group chat must not change after binding: %s", list.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/feishu/chats", "", admin); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"chat_id"`)) {
		t.Fatalf("chat options: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/feishu/chats", "", member); w.Code != http.StatusForbidden {
		t.Fatalf("member must not list chats: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/project-users", "", member); w.Code != http.StatusForbidden {
		t.Fatalf("member must not list users: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/project-users", "", admin); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(testMemberTwo)) {
		t.Fatalf("admin lists users: %d %s", w.Code, w.Body.String())
	}
}

func TestDevelopmentListEditableInMenuManagement(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	// 改清单定义会异步触发同步并写数据目录：等它结束再让 t.TempDir 清理，否则偶发 directory not empty
	defer h.svc.WaitListSync("dev", 5*time.Second)
	admin := mockAdminCookie(t, mux)
	if w := do(mux, http.MethodPut, "/api/lists/dev", `{"name":"改名无效","title_field":"功能点","assignee_field":"开发负责人","parent_field":"父记录","prompt_template":"处理 {功能点}"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("update development list: %d %s", w.Code, w.Body.String())
	}
	w := do(mux, http.MethodGet, "/api/lists", "", admin)
	for _, want := range []string{`"assignee_field":"开发负责人"`, `"title_field":"功能点"`, `"parent_field":"父记录"`, `"prompt_template":"处理 {功能点}"`, `"name":"开发清单"`} {
		if !bytes.Contains(w.Body.Bytes(), []byte(want)) {
			t.Fatalf("development list missing %s: %s", want, w.Body.String())
		}
	}
	// 开发清单的标题/负责人只存在清单定义上，不再写回旧的字段映射
	if w := do(mux, http.MethodGet, "/api/config", "", admin); getPath(t, w, "data", "bitable", "field_mapping", "assignee") == "开发负责人" {
		t.Fatalf("should not write field_mapping: %s", w.Body.String())
	}
}

func TestDefaultProject_UniformRulesAndMigration(t *testing.T) {
	h, mux, cfg, upsert := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)

	defaultReq := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("X-Workbench-Project", "default")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// 启动后新加且尚未加入任何项目的账号，不应自动进入百胜 iBPC
	if _, err := h.svc.UpsertWorkbenchUser(testMemberOne, "新成员", model.RoleMember); err != nil {
		t.Fatal(err)
	}
	sessOut, err := h.svc.CreateSession(testMemberOne)
	if err != nil {
		t.Fatal(err)
	}
	outside := &http.Cookie{Name: sessionCookieName, Value: sessOut.ID}
	if w := do(mux, http.MethodGet, "/api/projects", "", outside); w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte(`"id":"default"`)) {
		t.Fatalf("未加入成员不应自动看到百胜 iBPC: %d %s", w.Code, w.Body.String())
	}
	if w := defaultReq(http.MethodGet, "/api/lists", "", outside); w.Code != http.StatusNotFound {
		t.Fatalf("未加入成员不应访问 X-Workbench-Project=default 的 /api/lists: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/project-profile?project_id=default", "", outside); w.Code != http.StatusForbidden {
		t.Fatalf("未加入成员不应访问百胜 iBPC 个人配置: %d %s", w.Code, w.Body.String())
	}

	// 系统管理员可统一为百胜 iBPC 设置成员与项目管理员
	if w := do(mux, http.MethodPost, "/api/projects", `{"id":"default","name":"百胜 iBPC","member_ids":["`+testMemberOne+`"],"admin_ids":["`+testMemberOne+`"]}`, admin); w.Code != http.StatusOK {
		t.Fatalf("设置百胜 iBPC 成员与项目管理员失败: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/projects", "", outside); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"can_manage":true`)) {
		t.Fatalf("百胜 iBPC 项目管理员应获得管理权限: %d %s", w.Code, w.Body.String())
	}
	if w := defaultReq(http.MethodGet, "/api/lists", "", outside); w.Code != http.StatusOK {
		t.Fatalf("加入百胜 iBPC 后应可访问: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodPut, "/api/project-profile?project_id=default", `{"developer_name":"统一开发者","server":{"host":"10.0.0.9"}}`, outside); w.Code != http.StatusOK {
		t.Fatalf("百胜 iBPC 应支持通过 project-profile 读写个人开发环境: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/project-profile?project_id=default", "", outside); getPath(t, w, "data", "server", "host") != "10.0.0.9" {
		t.Fatalf("project-profile=default 未读回保存的开发机: %d %s", w.Code, w.Body.String())
	}

	// 启动迁移：已有历史用户自动写入百胜 iBPC 成员列表，旧群与旧描述一并迁移
	_ = upsert
	store2, err := storage.NewStore(cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store2.UpsertWorkbenchUser(testMemberTwo, "历史用户", ""); err != nil {
		t.Fatal(err)
	}
	pStore2 := storage.NewProjectStore(cfg.Snapshot().Server.DataDir)
	dp := pStore2.GetProject("default")
	dp.MemberIDs = nil
	dp.AdminIDs = nil
	dp.MembersManaged = false
	dp.Description = "默认主项目（面向百胜 iBPC 实施工程）"
	if err := pStore2.SaveProject(dp); err != nil {
		t.Fatal(err)
	}
	svc2 := service.NewWorkbenchService(cfg, store2)
	migrated := svc2.GetProject("default")
	if !migrated.MembersManaged || len(migrated.MemberIDs) == 0 || migrated.Description != "面向百胜 iBPC 实施工程" || migrated.GroupChatID != "oc_test" {
		t.Fatalf("启动迁移结果异常: %+v", migrated)
	}
}

func TestProjectMemberRolesPersistenceAndACL(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	systemAdmin := mockAdminCookie(t, mux)
	manager := memberCookie(t, h, testMemberOne, "项目管理员")
	member := memberCookie(t, h, testMemberTwo, "研发成员")
	const outsider = "ou_unassigned"

	save := func(cookie *http.Cookie, body map[string]any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := do(mux, http.MethodPost, "/api/projects", string(raw), cookie)
		if w.Code != wantStatus {
			t.Fatalf("save project: got %d, want %d: %s", w.Code, wantStatus, w.Body)
		}
		return w
	}
	save(systemAdmin, map[string]any{
		"id": "default", "name": "百胜 iBPC",
		"admin_ids": []string{testMemberOne}, "member_ids": []string{testMemberTwo},
		"member_roles": map[string]string{testMemberOne: "admin", testMemberTwo: "dev", outsider: "qa"},
	}, http.StatusOK)

	save(manager, map[string]any{"id": "default", "name": "改名保留角色"}, http.StatusOK)
	reloaded := storage.NewProjectStore(cfg.Snapshot().Server.DataDir).GetProject("default")
	if len(reloaded.MemberRoles) != 2 || reloaded.MemberRoles[testMemberOne] != "admin" || reloaded.MemberRoles[testMemberTwo] != "dev" {
		t.Fatalf("roles after an omitted update and disk reload: %+v", reloaded.MemberRoles)
	}
	projects := do(mux, http.MethodGet, "/api/projects", "", member)
	if projects.Code != http.StatusOK || bytes.Contains(projects.Body.Bytes(), []byte("member_roles")) {
		t.Fatalf("ordinary members must not receive the project role roster: %d %s", projects.Code, projects.Body)
	}
	save(member, map[string]any{"id": "default", "name": "未授权修改", "member_roles": map[string]string{testMemberTwo: "pm"}}, http.StatusForbidden)

	for _, role := range []string{"qa", "pm", "executive", "member", "dev"} {
		save(manager, map[string]any{
			"id": "default", "name": "百胜 iBPC",
			"admin_ids":    []string{testMemberTwo},
			"member_roles": map[string]string{testMemberOne: "admin", testMemberTwo: role},
		}, http.StatusOK)
		p := h.svc.GetProject("default")
		if service.ProjectMemberRole(p, testMemberTwo) != role || len(p.AdminIDs) != 1 || p.AdminIDs[0] != testMemberOne {
			t.Fatalf("project manager must be able to assign %q without changing admins: %+v", role, p)
		}
	}
	save(manager, map[string]any{
		"id": "default", "name": "百胜 iBPC",
		"member_ids":   []string{testMemberTwo, outsider},
		"member_roles": map[string]string{testMemberOne: "admin", testMemberTwo: "admin", outsider: "superuser"},
	}, http.StatusOK)
	p := h.svc.GetProject("default")
	if len(p.MemberRoles) != 1 || service.ProjectMemberRole(p, testMemberTwo) != "member" ||
		service.CanManageProject(p, &model.WorkbenchUser{OpenID: testMemberTwo, Role: model.RoleMember}) {
		t.Fatalf("invalid elevation or role survived: %+v", p)
	}

	save(systemAdmin, map[string]any{
		"id": "default", "name": "百胜 iBPC",
		"admin_ids": []string{testMemberTwo}, "member_ids": []string{testMemberOne},
		"member_roles": map[string]string{testMemberOne: "qa", testMemberTwo: "admin"},
	}, http.StatusOK)
	if err := h.svc.SaveProject(service.Actor{OpenID: testMemberOne}, p); !errors.Is(err, storage.ErrProjectChanged) {
		t.Fatalf("stale project write should not restore the previous admin roster: %v", err)
	}
	p = h.svc.GetProject("default")
	if service.ProjectMemberRole(p, testMemberTwo) != "admin" || service.ProjectMemberRole(p, testMemberOne) != "qa" {
		t.Fatalf("system admin's changes were lost: %+v", p)
	}

	save(systemAdmin, map[string]any{"id": "default", "name": "移除成员", "member_ids": []string{}}, http.StatusOK)
	if p := h.svc.GetProject("default"); len(p.MemberRoles) != 1 || p.MemberRoles[testMemberTwo] != "admin" {
		t.Fatalf("removed member's role should be discarded when the map is omitted: %+v", p.MemberRoles)
	}
	save(systemAdmin, map[string]any{"id": "default", "name": "清空角色映射", "member_roles": map[string]string{}}, http.StatusOK)
	p = h.svc.GetProject("default")
	if len(p.MemberRoles) != 0 || service.ProjectMemberRole(p, testMemberTwo) != "admin" {
		t.Fatalf("empty role map must retain legacy admin ownership: %+v", p)
	}
}
