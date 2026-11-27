package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func newAuthStack(t *testing.T, mock bool) (*Handler, *http.ServeMux, *config.AppConfig, func(openID, name string)) {
	t.Helper()
	dir := t.TempDir()
	var currentOpenID, currentName string
	currentOpenID = model.SeedAdminOpenID
	currentName = model.SeedAdminName
	feishu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/authen/v2/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                     0,
				"access_token":             "u-login-" + currentOpenID,
				"expires_in":               7200,
				"refresh_token":            "r-login",
				"refresh_token_expires_in": 86400,
			})
		case "/open-apis/authen/v1/user_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"name":       currentName,
					"open_id":    currentOpenID,
					"avatar_url": "https://example.com/a.png",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":999,"msg":"no"}`))
		}
	}))
	t.Cleanup(feishu.Close)

	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := "server:\n  addr: 127.0.0.1:8099\n  data_dir: " + dir + "\n  mock: false\nfeishu:\n  app_id: cli_test\n  app_secret: secret-value\n  oauth_redirect_uri: http://127.0.0.1:8099/api/feishu/oauth/callback\n  group_chat_id: oc_test\nbitable:\n  app_token: bascnTESTTOKEN\n  table_id: tbl_test\n"
	if mock {
		yaml = strings.Replace(yaml, "mock: false", "mock: true", 1)
	}
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Feishu.BaseURL = feishu.URL
	if mock {
		cfg.Server.Mock = true
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	setIdentity := func(openID, name string) {
		currentOpenID, currentName = openID, name
	}
	return h, mux, cfg, setIdentity
}

func do(mux *http.ServeMux, method, target, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if target == "/api/auth/mock-login" {
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "localhost"
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func cookieFrom(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName {
			return c
		}
	}
	return nil
}

func TestGateBlocksAnonymousAPI(t *testing.T) {
	_, mux, _, _ := newAuthStack(t, false)
	w := do(mux, http.MethodGet, "/api/conversations", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录任务接口应 401，实际 %d %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["need_login"] != true || body["code"] != float64(codeLoginRequired) {
		t.Fatalf("应返回 need_login / %d: %s", codeLoginRequired, w.Body.String())
	}
	health := do(mux, http.MethodGet, "/api/health", "", nil)
	if health.Code != http.StatusOK {
		t.Fatalf("健康检查应公开，实际 %d", health.Code)
	}
	cb := do(mux, http.MethodGet, "/api/feishu/oauth/callback", "", nil)
	if cb.Code == http.StatusUnauthorized {
		t.Fatal("OAuth 回调不应要求登录")
	}
}

func TestOAuthLoginSessionAndRejectStranger(t *testing.T) {
	h, mux, _, setID := newAuthStack(t, false)
	w := do(mux, http.MethodGet, "/api/auth/login?format=json", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("登录地址 %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(issued.Data.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := u.Query().Get("state")
	if !strings.HasPrefix(state, "login_") {
		t.Fatalf("登录 state 前缀不对: %s", state)
	}
	cb := do(mux, http.MethodGet, "/api/feishu/oauth/callback?code=abc&state="+url.QueryEscape(state), "", nil)
	if cb.Code != http.StatusFound || cb.Header().Get("Location") != "/" {
		t.Fatalf("登录回调应 302 到 /，实际 %d %s", cb.Code, cb.Header().Get("Location"))
	}
	c := cookieFrom(cb)
	if c == nil || c.HttpOnly == false || c.Value == "" {
		t.Fatalf("应写入 HttpOnly 会话 cookie: %+v", c)
	}
	me := do(mux, http.MethodGet, "/api/auth/me", "", c)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), model.SeedAdminOpenID) || !strings.Contains(me.Body.String(), `"role":"admin"`) {
		t.Fatalf("当前用户不对: %d %s", me.Code, me.Body.String())
	}
	if !h.svc.HasPersonalAuthorization(model.SeedAdminOpenID) {
		t.Fatal("登录应同时保存该用户的个人令牌")
	}

	// 首次授权的飞书同企业新成员会自动加入全局成员名单（role=member），但不分配任何项目
	const newcomerID = "ou_ffffffffffffffffffffffffffffffff"
	setID(newcomerID, "新同事")
	w2 := do(mux, http.MethodGet, "/api/auth/login?format=json", "", nil)
	var issued2 struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &issued2)
	u2, _ := url.Parse(issued2.Data.URL)
	cb2 := do(mux, http.MethodGet, "/api/feishu/oauth/callback?code=newcomer&state="+url.QueryEscape(u2.Query().Get("state")), "", nil)
	if cb2.Code != http.StatusFound || cb2.Header().Get("Location") != "/" {
		t.Fatalf("新成员首次授权应自动加入并跳转 /，实际 %d %s", cb2.Code, cb2.Body.String())
	}
	c2 := cookieFrom(cb2)
	if c2 == nil {
		t.Fatal("新成员自动开通后应下发会话 cookie")
	}
	me2 := do(mux, http.MethodGet, "/api/auth/me", "", c2)
	if me2.Code != http.StatusOK || !strings.Contains(me2.Body.String(), newcomerID) || !strings.Contains(me2.Body.String(), `"role":"member"`) {
		t.Fatalf("新成员身份不对: %d %s", me2.Code, me2.Body.String())
	}
	if !h.svc.HasPersonalAuthorization(newcomerID) {
		t.Fatal("新成员授权后应保留其个人令牌")
	}
	// 默认不分配任何项目：项目列表为空且无法访问默认项目数据
	projs := do(mux, http.MethodGet, "/api/projects", "", c2)
	if projs.Code != http.StatusOK || !strings.Contains(projs.Body.String(), `"data":[]`) {
		t.Fatalf("新成员默认不应分配任何项目: %d %s", projs.Code, projs.Body.String())
	}
	if convResp := do(mux, http.MethodGet, "/api/conversations", "", c2); convResp.Code != http.StatusForbidden {
		t.Fatalf("未加入项目的新成员不应访问项目会话: %d %s", convResp.Code, convResp.Body.String())
	}

	// 管理员显式移除该成员后，再点飞书登录必须拒绝且不留令牌
	if del := do(mux, http.MethodDelete, "/api/admin/users/"+newcomerID, "", c); del.Code != http.StatusOK {
		t.Fatalf("管理员移除成员失败: %d %s", del.Code, del.Body.String())
	}
	w3 := do(mux, http.MethodGet, "/api/auth/login?format=json", "", nil)
	var issued3 struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w3.Body.Bytes(), &issued3)
	u3, _ := url.Parse(issued3.Data.URL)
	denied := do(mux, http.MethodGet, "/api/feishu/oauth/callback?code=nope&state="+url.QueryEscape(u3.Query().Get("state")), "", nil)
	if denied.Code != http.StatusForbidden || !strings.Contains(denied.Body.String(), newcomerID) {
		t.Fatalf("被管理员移除的用户应被拒绝并展示 open_id: %d %s", denied.Code, denied.Body.String())
	}
	if cookieFrom(denied) != nil {
		t.Fatal("拒绝登录不应下发会话")
	}
	if h.svc.HasPersonalAuthorization(newcomerID) {
		t.Fatal("拒绝登录用户的令牌不应留下")
	}
}

func TestAdminMemberPermissionsAndMockLogin(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	mockRes := do(mux, http.MethodPost, "/api/auth/mock-login", "{}", nil)
	if mockRes.Code != http.StatusOK {
		t.Fatalf("模拟登录失败 %d %s", mockRes.Code, mockRes.Body.String())
	}
	adminCookie := cookieFrom(mockRes)
	if adminCookie == nil {
		t.Fatal("模拟登录没有 cookie")
	}

	memberID := "ou_11111111111111111111111111111111"
	add := do(mux, http.MethodPost, "/api/admin/users", `{"open_id":"`+memberID+`","name":"王成员","role":"member"}`, adminCookie)
	if add.Code != http.StatusOK {
		t.Fatalf("添加成员失败 %d %s", add.Code, add.Body.String())
	}
	badAdmin := do(mux, http.MethodPost, "/api/admin/users", `{"open_id":"`+model.ObsoleteAdminOpenID+`","name":"旧","role":"admin"}`, adminCookie)
	if badAdmin.Code != http.StatusBadRequest {
		t.Fatalf("旧 ID 不应能成为管理员: %d %s", badAdmin.Code, badAdmin.Body.String())
	}
	demote := do(mux, http.MethodPut, "/api/admin/users/"+model.SeedAdminOpenID, `{"role":"member"}`, adminCookie)
	if demote.Code != http.StatusBadRequest {
		t.Fatalf("不能降级种子管理员: %d %s", demote.Code, demote.Body.String())
	}
	del := do(mux, http.MethodDelete, "/api/admin/users/"+model.SeedAdminOpenID, "{}", adminCookie)
	if del.Code != http.StatusBadRequest {
		t.Fatalf("不能删除种子管理员: %d %s", del.Code, del.Body.String())
	}
	joinDefault := do(mux, http.MethodPost, "/api/projects", `{"id":"default","name":"百胜 iBPC","member_ids":["`+memberID+`"]}`, adminCookie)
	if joinDefault.Code != http.StatusOK {
		t.Fatalf("加入项目失败 %d %s", joinDefault.Code, joinDefault.Body.String())
	}

	sess, err := h.svc.CreateSession(memberID)
	if err != nil {
		t.Fatal(err)
	}
	memberCookie := &http.Cookie{Name: sessionCookieName, Value: sess.ID}
	forbidden := do(mux, http.MethodGet, "/api/admin/users", "", memberCookie)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("成员不能管理用户: %d %s", forbidden.Code, forbidden.Body.String())
	}
	tasks := do(mux, http.MethodGet, "/api/lists", "", memberCookie)
	if tasks.Code != http.StatusOK {
		t.Fatalf("成员应能使用工作台: %d %s", tasks.Code, tasks.Body.String())
	}

	cfg.Feishu.AppID = "cli_original"
	personal := do(mux, http.MethodPost, "/api/config", `{"server":{"mock":true},"feishu":{"app_id":"cli_hacked","app_secret":"hack"},"developer":{"server":{"host":"10.8.8.8","port":22}},"bitable":{"app_token":"bascnHACK","table_id":"tbl_hack","current_user":"王成员"}}`, memberCookie)
	if personal.Code != http.StatusOK || !strings.Contains(personal.Body.String(), `"personal_only":true`) {
		t.Fatalf("成员保存个人配置失败: %d %s", personal.Code, personal.Body.String())
	}
	if got := cfg.Snapshot().Feishu.AppID; got != "cli_original" {
		t.Fatalf("成员改掉了飞书 app_id: %s", got)
	}
	if got := cfg.Snapshot().Bitable.AppToken; got == "bascnHACK" {
		t.Fatal("成员改掉了多维表格 app_token")
	}
	// 开发者画像按人保存在 store 里：成员保存的是自己的，不再写进全局配置
	if got := h.svc.GetDevProfile(memberID).Server.Host; got != "10.8.8.8" {
		t.Fatalf("个人开发机未保存: %s", got)
	}
	if got := cfg.Snapshot().Developer.Server.Host; got != "" {
		t.Fatalf("成员保存个人画像不应改动全局配置: %s", got)
	}

	out := do(mux, http.MethodPost, "/api/auth/logout", "{}", adminCookie)
	if out.Code != http.StatusOK {
		t.Fatal(out.Body.String())
	}
	if do(mux, http.MethodGet, "/api/auth/me", "", adminCookie).Code != http.StatusUnauthorized {
		t.Fatal("退出后会话应失效")
	}
}

func TestMockLoginDisabledOutsideMock(t *testing.T) {
	_, mux, _, _ := newAuthStack(t, false)
	w := do(mux, http.MethodPost, "/api/auth/mock-login", "{}", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("非 mock 模式应拒绝模拟登录: %d %s", w.Code, w.Body.String())
	}
}

func TestProtectStaticRedirectsGuests(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	var got string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "page")
	})
	guard := h.ProtectStatic(next)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/login" {
		t.Fatalf("未登录首页应跳到 /login，实际 %d %s", w.Code, w.Header().Get("Location"))
	}
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	w = httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	if got != "/login.html" || w.Code != http.StatusOK {
		t.Fatalf("登录页应改写到 /login.html，path=%s code=%d", got, w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	w = httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录脚本应 401，实际 %d", w.Code)
	}
	for _, p := range []string{
		"/favicon-workbench.png?v=20261123brand",
		"/brand-workbench.png?v=20261123brand",
		"/apple-touch-icon.png?v=20261123brand",
		"/manifest.webmanifest?v=20261123brand",
		"/icons/icon-32.png",
		"/icons/icon-64.png",
		"/icons/icon-180.png",
		"/icons/icon-192.png",
		"/icons/icon-512.png",
		"/icons/icon-1024.png",
	} {
		req = httptest.NewRequest(http.MethodGet, p, nil)
		w = httptest.NewRecorder()
		guard.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("未登录应能读取工作台图标 %s，实际 %d", p, w.Code)
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/brand-dolphin.png", nil)
	w = httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("旧海豚图标不应再公开，实际 %d", w.Code)
	}

	login := do(mux, http.MethodPost, "/api/auth/mock-login", "{}", nil)
	c := cookieFrom(login)
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.AddCookie(c)
	w = httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	if w.Code != http.StatusOK || got != "/app.js" {
		t.Fatalf("登录后应能取到前端资源 path=%s code=%d", got, w.Code)
	}
}

func TestBindOAuthRequiresIssuedSessionAndOpenerOrigin(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberOne, "member")
	const origin = "http://127.0.0.1:8099"
	authURLPath := "/api/feishu/oauth/url?origin="
	if w := do(mux, http.MethodGet, authURLPath+url.QueryEscape("https://foreign.example"), "", admin); w.Code != http.StatusBadRequest {
		t.Fatalf("foreign opener origin: %d %s", w.Code, w.Body.String())
	}
	issue := func() string {
		t.Helper()
		w := do(mux, http.MethodGet, authURLPath+url.QueryEscape(origin), "", admin)
		raw, ok := getPath(t, w, "data", "url").(string)
		if w.Code != http.StatusOK || !ok {
			t.Fatalf("issue OAuth URL: %d %s", w.Code, w.Body.String())
		}
		u, err := url.Parse(raw)
		if err != nil || u.Query().Get("state") == "" {
			t.Fatalf("invalid OAuth URL: %v", err)
		}
		return "/api/feishu/oauth/callback?code=mock&state=" + url.QueryEscape(u.Query().Get("state"))
	}
	if w := do(mux, http.MethodGet, issue(), "", member); w.Code != http.StatusUnauthorized {
		t.Fatalf("other member used issued state: %d %s", w.Code, w.Body.String())
	}
	callback := issue()
	w := do(mux, http.MethodGet, callback, "", admin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `}, "http://127.0.0.1:8099");`) {
		t.Fatalf("callback should post only to the bound origin: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, callback, "", admin); w.Code != http.StatusBadRequest {
		t.Fatalf("replayed state: %d %s", w.Code, w.Body.String())
	}
}

func TestAuthStatusReportsExpiredGrantConsistently(t *testing.T) {
	_, _, cfg, _ := newAuthStack(t, false)
	store, err := storage.NewStore(cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	err = store.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: testMemberOne, AuthType: "oauth", AccessToken: "fresh", RefreshToken: "refresh",
		AuthorizedAt: now.Add(-365 * 24 * time.Hour), ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(cfg, service.NewWorkbenchService(cfg, store))
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	cookie := memberCookie(t, h, testMemberOne, "member")
	w := do(mux, http.MethodGet, "/api/feishu/auth/status", "", cookie)
	if w.Code != http.StatusOK ||
		getPath(t, w, "data", "is_authorized") != false ||
		getPath(t, w, "data", "need_reauth") != true ||
		getPath(t, w, "data", "auth_info", "need_reauth") != true ||
		getPath(t, w, "data", "auth_info", "has_auth") != true {
		t.Fatalf("inconsistent expired authorization: %d %s", w.Code, w.Body.String())
	}
}

func TestServiceError_MissingImageScopeReturnsNeedAuth(t *testing.T) {
	h, _, cleanup := setupTestServer(t)
	defer cleanup()
	w := httptest.NewRecorder()
	h.serviceError(w, http.StatusInternalServerError, "发送消息失败: ", errors.New("上传图片失败: 飞书 API 返回错误 [HTTP 400, code=99991679]: required [im:resource:upload, im:resource]"))
	if w.Code != http.StatusUnauthorized ||
		!strings.Contains(w.Body.String(), `"need_auth":true`) ||
		!strings.Contains(w.Body.String(), "im:resource") {
		t.Fatalf("expected 401 need_auth for missing im:resource scope, got %d %s", w.Code, w.Body.String())
	}
}

func TestLogoutReportsRevocationFailure(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	sess, err := h.svc.CreateSession(model.SeedAdminOpenID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.Server.DataDir, "workbench_store.json")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	res := do(mux, http.MethodPost, "/api/auth/logout", "{}", &http.Cookie{Name: sessionCookieName, Value: sess.ID})
	if res.Code != 500 || h.svc.SessionUser(sess.ID) == nil || len(res.Result().Cookies()) > 0 {
		t.Fatalf("failed logout: %d %s", res.Code, res.Body.String())
	}
}
