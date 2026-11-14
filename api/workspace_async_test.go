package api

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestWorkspaceAsyncRefreshSurvivesGatewayTimeout(t *testing.T) {
	h, mux, cleanup := newTestServer(t, &model.FeishuUserAuth{
		OpenID: model.SeedAdminOpenID, AccessToken: "test-user-token", ExpiresAt: time.Now().Add(time.Hour),
	})
	defer cleanup()
	var calls atomic.Int32
	var fail atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/open-apis/wiki/v2/spaces/project-space/nodes" ||
			r.URL.Query().Get("parent_node_token") != "project-node" ||
			r.Header.Get("Authorization") != "Bearer test-user-token" {
			t.Errorf("unexpected upstream request: %s", r.URL)
		}
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "upstream gateway error", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"node_token":"child-1","title":"项目文档"}]}}`))
	}))
	defer remote.Close()
	h.cfg.Server.Mock, h.cfg.Feishu.BaseURL = false, remote.URL

	backend := httptest.NewServer(mux)
	defer backend.Close()
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{ResponseHeaderTimeout: 300 * time.Millisecond}
	defer transport.CloseIdleConnections()
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	gateway := httptest.NewServer(proxy)
	defer gateway.Close()
	client := &http.Client{Timeout: 2 * time.Second}

	check := func(suffix string, want int) {
		t.Helper()
		requestURL := gateway.URL + "/api/workspace/browse?source=wiki&space=project-space&parent=project-node&async=1" + suffix
		res, err := client.Get(requestURL)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("status %d, want %d", res.StatusCode, want)
		}
	}

	// A worker waiting for the same actor lock must never delay the HTTP response.
	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unlock()
	go h.svc.WithActor(model.SeedAdminOpenID, func() {
		close(locked)
		<-release
	})
	<-locked
	check("&refresh=true", http.StatusAccepted)
	check("&refresh=true", http.StatusAccepted)
	check("", http.StatusAccepted)
	if calls.Load() != 0 {
		t.Fatal("upstream accessed while the actor lock was held")
	}
	unlock()

	// Poll until the pending refresh completes.
	path := "/api/workspace/browse?source=wiki&space=project-space&parent=project-node"
	deadline := time.Now().Add(2 * time.Second)
	for {
		res := do(mux, http.MethodGet, path, "", nil)
		if res.Code == http.StatusOK {
			if calls.Load() != 1 {
				t.Fatalf("duplicate upstream calls: %d", calls.Load())
			}
			break
		}
		if res.Code != http.StatusAccepted || time.Now().After(deadline) {
			t.Fatalf("poll did not return the directory: %d %s", res.Code, res.Body.String())
		}
		time.Sleep(5 * time.Millisecond)
	}

	fail.Store(true)
	if res := do(mux, http.MethodGet, path+"&refresh=true", "", nil); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("upstream failure was not converted to retryable JSON: %d %s", res.Code, res.Body.String())
	}
	check("", http.StatusServiceUnavailable)
	fail.Store(false)
	if res := do(mux, http.MethodGet, path+"&refresh=true", "", nil); res.Code != http.StatusOK {
		t.Fatalf("explicit retry did not bypass failure cooldown: %d %s", res.Code, res.Body.String())
	}
	check("", http.StatusOK)
}
