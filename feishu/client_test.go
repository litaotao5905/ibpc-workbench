package feishu

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

// newTestConfig 构造指向 httptest 服务的配置
func newTestConfig(baseURL string) *config.AppConfig {
	cfg := &config.AppConfig{}
	cfg.Feishu.BaseURL = baseURL
	cfg.Feishu.AppID = "cli_test"
	cfg.Feishu.AppSecret = "test_secret"
	return cfg
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func tenantHandler(counter *int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(counter, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-tenant", "expire": 7200})
	}
}

func TestRefresh_V2RootFields_PersistsAndRotatesRefreshToken(t *testing.T) {
	var refreshCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&refreshCalls, 1)
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["grant_type"] != "refresh_token" || body["refresh_token"] != "rt-old" {
			writeJSON(w, 400, map[string]any{"code": 20037, "error": "invalid_grant", "error_description": "bad refresh token"})
			return
		}
		writeJSON(w, 200, map[string]any{
			"code":                     0,
			"access_token":             "at-new",
			"expires_in":               7200,
			"refresh_token":            "rt-new",
			"refresh_token_expires_in": 604800,
			"token_type":               "Bearer",
			"scope":                    "offline_access",
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	c.SetUserAuth(&model.FeishuUserAuth{
		AccessToken:     "at-old",
		ExpiresAt:       time.Now().Add(-time.Minute),
		RefreshToken:    "rt-old",
		RefreshExpireAt: time.Now().Add(24 * time.Hour),
		Name:            "测试用户",
	})

	var mu sync.Mutex
	var persisted []*model.FeishuUserAuth
	c.SetAuthPersistHook(func(a *model.FeishuUserAuth) {
		mu.Lock()
		defer mu.Unlock()
		persisted = append(persisted, a)
	})

	// 并发获取令牌，只应刷新一次
	var wg sync.WaitGroup
	tokens := make([]string, 8)
	errs := make([]error, 8)
	for i := range tokens {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tokens[i], errs[i] = c.GetEffectiveToken()
		}(i)
	}
	wg.Wait()
	for i := range tokens {
		if errs[i] != nil {
			t.Fatalf("GetEffectiveToken error: %v", errs[i])
		}
		if tokens[i] != "at-new" {
			t.Fatalf("token[%d] = %q, want at-new", i, tokens[i])
		}
	}
	if n := atomic.LoadInt32(&refreshCalls); n != 1 {
		t.Fatalf("refresh calls = %d, want 1", n)
	}

	auth := c.GetUserAuth()
	if auth.AccessToken != "at-new" || auth.RefreshToken != "rt-new" {
		t.Fatalf("auth not updated: access=%q refresh=%q", auth.AccessToken, auth.RefreshToken)
	}
	if d := time.Until(auth.RefreshExpireAt); d < 6*24*time.Hour || d > 8*24*time.Hour {
		t.Fatalf("RefreshExpireAt not based on refresh_token_expires_in: %v", d)
	}
	if auth.Name != "测试用户" {
		t.Fatalf("profile fields lost after refresh: %q", auth.Name)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(persisted) != 1 {
		t.Fatalf("persist hook calls = %d, want 1", len(persisted))
	}
	if persisted[0].RefreshToken != "rt-new" || persisted[0].AccessToken != "at-new" {
		t.Fatalf("persisted auth wrong: %+v", persisted[0].RefreshToken)
	}

	// GetUserAuth 返回副本：修改不影响内部状态
	auth.AccessToken = "tampered"
	if c.GetUserAuth().AccessToken != "at-new" {
		t.Fatalf("GetUserAuth should return a copy")
	}
	if c.UserAuthNeedsReauth() {
		t.Fatalf("should not need reauth after successful refresh")
	}
}

func TestRefreshFailure_ReturnsErrUserAuthExpired_NoTenantFallback(t *testing.T) {
	var refreshCalls, tenantCalls, apiCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&refreshCalls, 1)
		writeJSON(w, 400, map[string]any{"code": 20037, "error": "invalid_grant", "error_description": "refresh token revoked"})
	})
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&apiCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	c.SetUserAuth(&model.FeishuUserAuth{
		AccessToken:  "at-old",
		ExpiresAt:    time.Now().Add(-time.Minute),
		RefreshToken: "rt-old",
	})

	_, err := c.DoRequest("GET", "/open-apis/bitable/v1/apps/app1/tables", nil)
	if !errors.Is(err, ErrUserAuthExpired) {
		t.Fatalf("want ErrUserAuthExpired, got %v", err)
	}
	if strings.Contains(err.Error(), "rt-old") || strings.Contains(err.Error(), "at-old") {
		t.Fatalf("error leaks token: %v", err)
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("must not fall back to tenant token, tenant calls = %d", n)
	}
	if n := atomic.LoadInt32(&apiCalls); n != 0 {
		t.Fatalf("api should not be called with expired token, calls = %d", n)
	}
	if !c.UserAuthNeedsReauth() {
		t.Fatalf("UserAuthNeedsReauth should be true")
	}

	// 冷却期内不再请求刷新
	_, err = c.DoRequest("GET", "/open-apis/bitable/v1/apps/app1/tables", nil)
	if !errors.Is(err, ErrUserAuthExpired) {
		t.Fatalf("want ErrUserAuthExpired on second call, got %v", err)
	}
	if n := atomic.LoadInt32(&refreshCalls); n != 1 {
		t.Fatalf("refresh calls = %d, want 1 (cooldown)", n)
	}

	// 重新授权后恢复
	c.SetUserAuth(&model.FeishuUserAuth{AccessToken: "at-fresh", ExpiresAt: time.Now().Add(time.Hour)})
	if c.UserAuthNeedsReauth() {
		t.Fatalf("UserAuthNeedsReauth should reset after SetUserAuth")
	}
	if _, err := c.DoRequest("GET", "/open-apis/bitable/v1/apps/app1/tables", nil); err != nil {
		t.Fatalf("request after reauth failed: %v", err)
	}
}

func TestDoRequest_ServerRejectsToken_RefreshesAndRetries(t *testing.T) {
	var apiCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "access_token": "at-new", "expires_in": 7200, "refresh_token": "rt-new", "refresh_token_expires_in": 604800})
	})
	mux.HandleFunc("/open-apis/test", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&apiCalls, 1)
		if r.Header.Get("Authorization") != "Bearer at-new" {
			writeJSON(w, 400, map[string]any{"code": 99991677, "msg": "token expired"})
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "msg": "ok"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	c.SetUserAuth(&model.FeishuUserAuth{
		AccessToken:  "at-old",
		ExpiresAt:    time.Now().Add(time.Hour), // 本地认为未过期，但服务端已拒绝
		RefreshToken: "rt-old",
	})
	if _, err := c.DoRequest("GET", "/open-apis/test", nil); err != nil {
		t.Fatalf("DoRequest: %v", err)
	}
	if n := atomic.LoadInt32(&apiCalls); n != 2 {
		t.Fatalf("api calls = %d, want 2", n)
	}
}

func TestNoUserAuth_UsesTenantToken(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/test", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t-tenant" {
			w.WriteHeader(401)
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	if _, err := c.DoRequest("GET", "/open-apis/test", nil); err != nil {
		t.Fatalf("DoRequest: %v", err)
	}
	if c.GetUserAuth() != nil {
		t.Fatalf("GetUserAuth should be nil")
	}
	if c.UserAuthNeedsReauth() {
		t.Fatalf("no user auth -> no reauth needed")
	}
}

func TestVerifyManualToken_InvalidNotSaved(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v1/user_info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, map[string]any{"code": 99991668, "msg": "invalid access token"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	if _, err := c.VerifyManualToken("u-bad"); err == nil {
		t.Fatalf("expected error for invalid manual token")
	}
	if c.GetUserAuth() != nil {
		t.Fatalf("invalid manual token must not be saved")
	}
}

func TestGenerateOAuthURL_UsesAccountsEndpoint(t *testing.T) {
	c := NewClient(newTestConfig("http://unused"))
	u := c.GenerateOAuthURL("http://localhost/cb", "st")
	if !strings.HasPrefix(u, "https://accounts.feishu.cn/open-apis/authen/v1/authorize?") {
		t.Fatalf("unexpected oauth url: %s", u)
	}
}

// readBody 辅助读取请求体
func readBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read body: %v", err)
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Errorf("unmarshal body: %v", err)
	}
	return m
}
