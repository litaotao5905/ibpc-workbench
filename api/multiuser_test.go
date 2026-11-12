package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

const (
	testMemberOne = "ou_11111111111111111111111111111111"
	testMemberTwo = "ou_22222222222222222222222222222222"
)

func mockAdminCookie(t *testing.T, mux *http.ServeMux) *http.Cookie {
	t.Helper()
	w := do(mux, http.MethodPost, "/api/auth/mock-login", "{}", nil)
	c := cookieFrom(w)
	if w.Code != http.StatusOK || c == nil {
		t.Fatalf("模拟登录失败 %d %s", w.Code, w.Body.String())
	}
	return c
}

func memberCookie(t *testing.T, h *Handler, openID, name string) *http.Cookie {
	t.Helper()
	if _, err := h.svc.UpsertWorkbenchUser(openID, name, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	sess, err := h.svc.CreateSession(openID)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: sess.ID}
}

// getPath 从 JSON 响应里按路径取值，取不到返回 nil
func getPath(t *testing.T, w *httptest.ResponseRecorder, path ...string) any {
	t.Helper()
	var cur any
	if err := json.Unmarshal(w.Body.Bytes(), &cur); err != nil {
		t.Fatalf("响应不是 JSON: %v\n%s", err, w.Body.String())
	}
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func devPayload(host, password, token string) string {
	// 管理员保存时 server.mock 会按请求值写入（前端总是带全量配置），测试里也要带上，免得把 mock 模式关掉
	return fmt.Sprintf(`{"server":{"mock":true},"developer":{"server":{"host":%q,"port":22,"username":"u","password":%q},"git":{"repo_url":"https://g/%s.git","token":%q,"branch":"dev"}}}`,
		host, password, host, token)
}

func TestConfig_ProfilesArePerUserAndMemberSeesTrimmedConfig(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	m1 := memberCookie(t, h, testMemberOne, "陶雨")
	m2 := memberCookie(t, h, testMemberTwo, "王五")

	for _, c := range []struct {
		cookie *http.Cookie
		body   string
	}{
		{admin, devPayload("10.1.1.1", "admin-pass", "admin-token")},
		{m1, devPayload("10.2.2.2", "m1-pass", "m1-token")},
	} {
		if w := do(mux, http.MethodPost, "/api/config", c.body, c.cookie); w.Code != http.StatusOK {
			t.Fatalf("保存失败 %d %s", w.Code, w.Body.String())
		}
	}

	ga := do(mux, http.MethodGet, "/api/config", "", admin)
	g1 := do(mux, http.MethodGet, "/api/config", "", m1)
	g2 := do(mux, http.MethodGet, "/api/config", "", m2)
	if h := str(getPath(t, ga, "data", "developer", "server", "host")); h != "10.1.1.1" {
		t.Errorf("管理员应读到自己的 host，实际 %q", h)
	}
	if h := str(getPath(t, g1, "data", "developer", "server", "host")); h != "10.2.2.2" {
		t.Errorf("成员甲应读到自己的 host，实际 %q", h)
	}
	if h := str(getPath(t, g2, "data", "developer", "server", "host")); h != "" {
		t.Errorf("没保存过的成员乙读到的应是空画像，实际 %q", h)
	}
	if n := str(getPath(t, g2, "data", "developer", "developer_name")); n != "王五" {
		t.Errorf("没保存过的成员乙，姓名应默认显示飞书姓名，实际 %q", n)
	}
	for _, w := range []*httptest.ResponseRecorder{ga, g1} {
		if str(getPath(t, w, "data", "developer", "server", "password")) != "******" || str(getPath(t, w, "data", "developer", "git", "token")) != "******" {
			t.Errorf("密码 / Token 应打码: %s", w.Body.String())
		}
	}
	for _, leak := range []string{"admin-pass", "admin-token", "m1-pass", "m1-token"} {
		for _, w := range []*httptest.ResponseRecorder{ga, g1, g2} {
			if strings.Contains(w.Body.String(), leak) {
				t.Errorf("响应里出现了明文凭据 %q", leak)
			}
		}
	}
	// 全局配置不再被任何人的画像改写
	if got := cfg.Snapshot().Developer; got.Server.Host != "" || got.Server.Password != "" {
		t.Errorf("全局配置的 developer 段不应被改写: %+v", got)
	}

	// 成员拿不到租户配置，管理员可以
	for _, p := range [][]string{
		{"data", "feishu", "app_id"}, {"data", "feishu", "group_chat_id"}, {"data", "feishu", "bot_user_id"}, {"data", "feishu", "oauth_redirect_uri"},
		{"data", "bitable", "app_token"}, {"data", "bitable", "view_id"}, {"data", "server", "addr"}, {"data", "server", "data_dir"},
	} {
		if v := str(getPath(t, g1, p...)); v != "" {
			t.Errorf("成员不应拿到 %s，实际 %q", strings.Join(p[1:], "."), v)
		}
	}
	if str(getPath(t, ga, "data", "feishu", "app_id")) != "cli_test" || str(getPath(t, ga, "data", "bitable", "app_token")) != "bascnTESTTOKEN" {
		t.Errorf("管理员应拿到完整租户配置: %s", ga.Body.String())
	}
	if str(getPath(t, g1, "data", "bitable", "table_id")) != "tbl_test" || str(getPath(t, g1, "data", "bitable", "field_mapping", "status")) == "" {
		t.Errorf("成员仍应拿到页面必需的字段: %s", g1.Body.String())
	}
	// 成员保存后的响应同样是裁剪过的
	w := do(mux, http.MethodPost, "/api/config", devPayload("10.2.2.3", "******", ""), m1)
	if str(getPath(t, w, "data", "feishu", "app_id")) != "" || str(getPath(t, w, "data", "developer", "server", "host")) != "10.2.2.3" {
		t.Errorf("成员保存后的响应不对: %s", w.Body.String())
	}
	// 掩码没有覆盖原密码
	if p := h.svc.GetDevProfile(testMemberOne).Server.Password; p != "m1-pass" {
		t.Errorf("掩码提交不应覆盖原密码，实际 %q", p)
	}
}

func TestDevDoc_PerUserVisibilityRotateAndMissingProfile(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	m1 := memberCookie(t, h, testMemberOne, "陶雨")
	if w := do(mux, http.MethodPost, "/api/config", devPayload("10.1.1.1", "admin-pass", "admin-token"), admin); w.Code != http.StatusOK {
		t.Fatalf("保存失败 %d %s", w.Code, w.Body.String())
	}
	w := do(mux, http.MethodPost, "/api/tasks-dispatch", `{"task_id":"general","conversation_title":"管理员话题","attach_dev_profile":true}`, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("管理员发起失败 %d %s", w.Code, w.Body.String())
	}
	adminDoc := str(getPath(t, w, "data", "conversation", "doc_url"))
	if adminDoc == "" {
		t.Fatalf("管理员应生成了私密文档: %s", w.Body.String())
	}

	if g := do(mux, http.MethodGet, "/api/dev-doc", "", admin); getPath(t, g, "data", "exists") != true || str(getPath(t, g, "data", "url")) != adminDoc {
		t.Errorf("管理员应看到自己的文档: %s", g.Body.String())
	}
	if g := do(mux, http.MethodGet, "/api/dev-doc", "", m1); getPath(t, g, "data", "exists") != false || str(getPath(t, g, "data", "url")) != "" {
		t.Errorf("成员看不到管理员的文档: %s", g.Body.String())
	}
	// 成员「重新生成」不影响管理员的记录
	if r := do(mux, http.MethodPost, "/api/dev-doc/rotate", "{}", m1); r.Code != http.StatusBadRequest {
		t.Fatalf("成员没有画像，重新生成应返回 400: %d %s", r.Code, r.Body.String())
	}
	if g := do(mux, http.MethodGet, "/api/dev-doc", "", admin); getPath(t, g, "data", "exists") != true {
		t.Errorf("成员的操作不应清掉管理员的文档记录: %s", g.Body.String())
	}

	// 成员没有保存过自己的画像，附带凭据发起：明确提示去个人配置，而不是拿管理员的生成文档
	d := do(mux, http.MethodPost, "/api/tasks-dispatch", `{"task_id":"general","conversation_title":"成员话题","attach_dev_profile":true}`, m1)
	if d.Code != http.StatusBadRequest || !strings.Contains(d.Body.String(), "个人配置") {
		t.Errorf("没有画像时应返回 400 并提示去个人配置: %d %s", d.Code, d.Body.String())
	}
	// 不附带时照常能发起，发起人是成员自己
	d = do(mux, http.MethodPost, "/api/tasks-dispatch", `{"task_id":"general","conversation_title":"成员话题"}`, m1)
	if d.Code != http.StatusOK || str(getPath(t, d, "data", "conversation", "creator_name")) != "陶雨" || str(getPath(t, d, "data", "initial_msg", "sender_name")) != "陶雨" {
		t.Errorf("成员发起的会话，发起人应是成员自己: %d %s", d.Code, d.Body.String())
	}
	if r := do(mux, http.MethodPost, "/api/dev-doc/rotate", "{}", admin); r.Code != http.StatusOK {
		t.Fatalf("rotate 失败 %d %s", r.Code, r.Body.String())
	}
	if g := do(mux, http.MethodGet, "/api/dev-doc", "", admin); getPath(t, g, "data", "exists") != true || str(getPath(t, g, "data", "url")) == adminDoc {
		t.Errorf("管理员重新生成后应保存新文档作为有效版本: %s", g.Body.String())
	}
}

// 没有个人令牌的成员点「解除授权」，不能把管理员的令牌删掉
func TestClearAuth_OnlyAffectsTheCaller(t *testing.T) {
	h, mux, _, setIdentity := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	m1 := memberCookie(t, h, testMemberOne, "陶雨")

	setIdentity(model.SeedAdminOpenID, model.SeedAdminName)
	if w := do(mux, http.MethodPost, "/api/feishu/auth/token", `{"access_token":"u-admin-token"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("管理员绑定令牌失败 %d %s", w.Code, w.Body.String())
	}
	isAuthorized := func(c *http.Cookie) any {
		return getPath(t, do(mux, http.MethodGet, "/api/feishu/auth/status", "", c), "data", "is_authorized")
	}
	if isAuthorized(admin) != true {
		t.Fatal("管理员应已授权")
	}
	if isAuthorized(m1) != false {
		t.Fatal("成员没有授权，不应看到管理员的授权状态")
	}

	if w := do(mux, http.MethodPost, "/api/feishu/auth/clear", "{}", m1); w.Code != http.StatusOK {
		t.Fatalf("clear 失败 %d %s", w.Code, w.Body.String())
	}
	if isAuthorized(admin) != true {
		t.Fatal("成员点「解除授权」不应删掉管理员的令牌")
	}
	if w := do(mux, http.MethodPost, "/api/feishu/auth/clear", "{}", admin); w.Code != http.StatusOK {
		t.Fatalf("clear 失败 %d %s", w.Code, w.Body.String())
	}
	if isAuthorized(admin) != false {
		t.Fatal("管理员自己解除授权后应为未授权")
	}
}

func TestServiceErrorMapping(t *testing.T) {
	h, _, _, _ := newAuthStack(t, true)
	cases := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("%w: om_x", service.ErrRemoteMessageNotFound), http.StatusConflict},
		{fmt.Errorf("包装: %w", service.ErrAuthMismatch), http.StatusConflict},
		{service.ErrDevProfileEmpty, http.StatusBadRequest},
		{service.ErrNoActor, http.StatusBadRequest},
		{errors.New("别的错误"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		h.serviceError(w, http.StatusInternalServerError, "前缀: ", c.err)
		if w.Code != c.want {
			t.Errorf("%v → HTTP %d，期望 %d", c.err, w.Code, c.want)
		}
	}
	// 业务错误的提示原文透出（不加「前缀」），方便用户看懂该做什么
	w := httptest.NewRecorder()
	h.serviceError(w, http.StatusInternalServerError, "发起协同话题失败: ", service.ErrDevProfileEmpty)
	if !strings.Contains(w.Body.String(), "个人配置") || strings.Contains(w.Body.String(), "发起协同话题失败") {
		t.Errorf("提示不对: %s", w.Body.String())
	}
}

// 「和我相关」：按本人填的姓名过滤，没填则用飞书姓名；各人互不影响
func TestTasks_OnlyMineUsesOwnName(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	m1 := memberCookie(t, h, testMemberOne, "陶雨")
	count := func(c *http.Cookie) (int, []any) {
		w := do(mux, http.MethodGet, "/api/tasks?only_mine=true", "", c)
		list, _ := getPath(t, w, "data").([]any)
		return len(list), list
	}
	if n, _ := count(admin); n == 0 {
		t.Fatal("管理员（李涛涛）应有自己的开发项")
	}
	if n, _ := count(m1); n != 0 {
		t.Fatalf("成员陶雨没有自己的开发项，却看到 %d 条", n)
	}
	// 陶雨把过滤姓名改成多维表格里的写法
	if w := do(mux, http.MethodPost, "/api/config", `{"developer":{"developer_name":"张工"}}`, m1); w.Code != http.StatusOK {
		t.Fatalf("保存失败 %d %s", w.Code, w.Body.String())
	}
	n, list := count(m1)
	if n == 0 {
		t.Fatal("改成「张工」后应看到张工的开发项")
	}
	for _, it := range list {
		if a := str(it.(map[string]any)["assignee"]); !strings.Contains(a, "张工") {
			t.Errorf("过滤结果里出现了别人的开发项: %q", a)
		}
	}
	if n, _ := count(admin); n == 0 {
		t.Error("陶雨改名不应影响管理员的过滤结果")
	}
}
