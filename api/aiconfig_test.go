package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAIConfig_PermissionsAndKeyHandling(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberOne, "成员一")

	for _, c := range []struct{ m, p string }{{http.MethodGet, "/api/ai-config"}, {http.MethodPut, "/api/ai-config"}, {http.MethodPost, "/api/ai-config/test"}} {
		if w := do(mux, c.m, c.p, `{}`, member); w.Code != http.StatusForbidden {
			t.Fatalf("成员 %s %s 应 403: %d", c.m, c.p, w.Code)
		}
	}
	if w := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"ftp://x","api_key":"k","model":"m"}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("非 http 地址应拒绝: %d", w.Code)
	}
	w := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"https://api.x.com/v1/","api_key":"sk-secret-abcd","model":"m1","timeout_seconds":30}`, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("保存失败: %d %s", w.Code, w.Body.String())
	}
	w = do(mux, http.MethodGet, "/api/ai-config", "", admin)
	if strings.Contains(w.Body.String(), "sk-secret") {
		t.Fatal("GET 泄露了 key")
	}
	if str(getPath(t, w, "data", "key_hint")) != "****abcd" || str(getPath(t, w, "data", "base_url")) != "https://api.x.com/v1" || getPath(t, w, "data", "has_key") != true {
		t.Fatalf("GET 内容不对: %s", w.Body.String())
	}
	do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"https://api.x.com/v1","api_key":"","model":"m2"}`, admin)
	if c := h.svc.GetAIConfigView(); c.KeyHint != "****abcd" || c.Model != "m2" {
		t.Fatalf("空 key 应保持原值: %+v", c)
	}
	do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"https://api.x.com/v1","api_key":"-","model":"m2"}`, admin)
	if c := h.svc.GetAIConfigView(); c.HasKey {
		t.Fatalf("\"-\" 应清除 key: %+v", c)
	}
}

func TestAIConfig_TestConnection(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := mockAdminCookie(t, mux)
	const key = "sk-test-key-9876"
	var gotPath, gotAuth string
	var gotBody map[string]interface{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		if strings.HasSuffix(r.URL.Path, "/bad/chat/completions") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + key + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer fake.Close()

	if w := do(mux, http.MethodPost, "/api/ai-config/test", "", admin); str(getPath(t, w, "data", "error")) != "AI 能力未配置" {
		t.Fatalf("未配置应提示: %s", w.Body.String())
	}
	do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"`+fake.URL+`/v1","api_key":"`+key+`","model":"deepseek-chat"}`, admin)
	w := do(mux, http.MethodPost, "/api/ai-config/test", "", admin)
	if getPath(t, w, "data", "ok") != true || str(getPath(t, w, "data", "reply")) != "ok" {
		t.Fatalf("测试应成功: %s", w.Body.String())
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer "+key || gotBody["model"] != "deepseek-chat" || gotBody["max_tokens"] != float64(16) || gotBody["temperature"] != 0.2 {
		t.Fatalf("请求不对: %s %s %v", gotPath, gotAuth, gotBody)
	}
	msgs, _ := gotBody["messages"].([]interface{})
	if len(msgs) != 1 || !strings.Contains(msgs[0].(map[string]interface{})["content"].(string), "ok") {
		t.Fatalf("messages 不对: %v", gotBody["messages"])
	}
	// 临时传入未保存的地址（以 /chat/completions 结尾直接用），key 为空沿用已存
	w = do(mux, http.MethodPost, "/api/ai-config/test", `{"base_url":"`+fake.URL+`/bad/chat/completions","api_key":"","model":"x"}`, admin)
	if getPath(t, w, "data", "ok") == true || getPath(t, w, "data", "http_status") != float64(401) {
		t.Fatalf("应 401 失败: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), key) || gotPath != "/bad/chat/completions" {
		t.Fatalf("错误信息泄露 key 或路径不对: %s %s", w.Body.String(), gotPath)
	}
	if c := h.svc.GetAIConfigView(); c.Model != "deepseek-chat" {
		t.Fatal("测试不应落盘")
	}
}
