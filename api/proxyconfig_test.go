package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
)

func TestProxyConfigPermissionsAndProbe(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, false)
	sess, err := h.svc.CreateSession(model.SeedAdminOpenID)
	if err != nil {
		t.Fatal(err)
	}
	admin := &http.Cookie{Name: sessionCookieName, Value: sess.ID}
	member := memberCookie(t, h, testMemberOne, "成员一")
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/proxy-config"},
		{http.MethodPut, "/api/proxy-config"},
		{http.MethodPost, "/api/proxy-config/test"},
	} {
		if w := do(mux, r.method, r.path, "{}", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", r.method, r.path, w.Code)
		}
		if w := do(mux, r.method, r.path, "{}", member); w.Code != http.StatusForbidden {
			t.Errorf("member %s %s: %d", r.method, r.path, w.Code)
		}
	}
	w := do(mux, http.MethodPut, "/api/proxy-config", `{"enabled":true,"scope":"global","proxy_url":"http://user:proxy-secret@proxy.example"}`, admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "proxy-secret") || getPath(t, w, "data", "has_auth") != true {
		t.Fatalf("unexpected save response: %d %s", w.Code, w.Body.String())
	}
	w = do(mux, http.MethodGet, "/api/proxy-config", "", admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "proxy-secret") || getPath(t, w, "data", "effective_mode") != "custom" {
		t.Fatalf("unexpected view: %d %s", w.Code, w.Body.String())
	}
	w = do(mux, http.MethodPut, "/api/proxy-config", `{"proxy_url":"socks5://user:proxy-secret@proxy.example"}`, admin)
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "proxy-secret") {
		t.Fatalf("expected redacted validation failure: %d %s", w.Code, w.Body.String())
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer fake.Close()
	body := fmt.Sprintf(`{"config":{"enabled":true,"proxy_url":%q},"target_url":"http://model.invalid/"}`, fake.URL)
	w = do(mux, http.MethodPost, "/api/proxy-config/test", body, admin)
	if w.Code != http.StatusOK || getPath(t, w, "data", "ok") != true || getPath(t, w, "data", "http_status") != float64(400) {
		t.Fatalf("unexpected probe response: %d %s", w.Code, w.Body.String())
	}
	view := h.svc.GetProxyConfigView()
	if !view.HasAuth || view.Scope != "global" {
		t.Fatal("probe overwrote saved configuration")
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	w = do(mux, http.MethodPut, "/api/proxy-config", string(raw), admin)
	if w.Code != http.StatusOK || getPath(t, w, "data", "has_auth") != true {
		t.Fatalf("masked URL round trip failed: %d %s", w.Code, w.Body.String())
	}
}

func TestProxyConfigCenterChange(t *testing.T) {
	h, mux, admin, llm, cleanup := setupCC(t)
	defer cleanup()
	catalog := do(mux, http.MethodGet, "/api/config-center/catalog", "", admin)
	if item := ccItemIDs(t, catalog)["sys.proxy"]; item["writable"] != true || item["settings"] != "system:proxy" {
		t.Fatalf("missing proxy config center entry: %v", item)
	}
	llm.replies = []string{
		toolCallReply("read-proxy", "read_config", map[string]any{"item_id": "sys.proxy"}),
		toolCallReply("set-proxy", "propose_change", map[string]any{
			"item_id": "sys.proxy",
			"patch":   map[string]any{"enabled": true, "scope": "ai", "proxy_url": "http://u:model-supplied-secret@proxy.example"},
		}),
		textReply("请确认网络代理设置。"),
	}
	w := do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"配置 AI 网络代理"}]}`, admin)
	items, _ := getPath(t, w, "data", "proposals").([]any)
	if w.Code != http.StatusOK || len(items) != 1 || strings.Contains(w.Body.String(), "model-supplied-secret") {
		t.Fatalf("unexpected proposal: %d %s", w.Code, w.Body.String())
	}
	id := items[0].(map[string]any)["id"].(string)
	w = do(mux, http.MethodPost, "/api/config-center/proposals/"+id+"/apply",
		`{"confirm":true,"secrets":{"proxy_url":"http://u:admin-entered-secret@proxy.example"}}`, admin)
	v := h.svc.GetProxyConfigView()
	if w.Code != http.StatusOK || !v.Enabled || !v.HasAuth || strings.Contains(w.Body.String(), "admin-entered-secret") {
		t.Fatalf("unexpected apply result: %d %s", w.Code, w.Body.String())
	}
}
