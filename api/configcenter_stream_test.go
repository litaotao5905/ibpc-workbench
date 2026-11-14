package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestConfigCenterStreamSurvivesGatewayHeaderTimeout(t *testing.T) {
	_, mux, admin, _, cleanup := setupCC(t)
	defer cleanup()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, textReply("配置已读取，尚未修改。"))
	}))
	defer slow.Close()
	if w := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"`+slow.URL+`","api_key":"test","model":"test"}`, admin); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	backend := httptest.NewServer(mux)
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	transport := &http.Transport{ResponseHeaderTimeout: 100 * time.Millisecond}
	defer transport.CloseIdleConnections()
	proxy.Transport = transport
	gateway := httptest.NewServer(proxy)
	defer gateway.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	body := `{"messages":[{"role":"user","content":"查看默认开发机配置，不要修改"}]}`
	for _, stream := range []bool{false, true} {
		path := "/api/config-center/chat"
		if stream {
			path += "?stream=1"
		}
		req, _ := http.NewRequest(http.MethodPost, gateway.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(admin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if !stream {
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("expected legacy idle gateway 502, got %d", resp.StatusCode)
			}
			resp.Body.Close()
			continue
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "application/x-ndjson") {
			t.Fatalf("stream headers: %d %v", resp.StatusCode, resp.Header)
		}
		decoder := json.NewDecoder(resp.Body)
		var event struct {
			Type     string
			Status   int
			Response map[string]any
		}
		if err := decoder.Decode(&event); err != nil || event.Type != "progress" {
			t.Fatalf("missing immediate progress: %+v %v", event, err)
		}
		for event.Type != "result" {
			if err := decoder.Decode(&event); err != nil {
				t.Fatal(err)
			}
		}
		resp.Body.Close()
		if event.Status != 200 || event.Response["code"] != float64(0) {
			t.Fatalf("unexpected final result: %+v", event)
		}
	}
}

func TestConfigCenterStreamHeartbeatAndStructuredError(t *testing.T) {
	w := httptest.NewRecorder()
	ccStreamChat(w, httptest.NewRequest(http.MethodPost, "/", nil), 5*time.Millisecond, func() (int, map[string]any) {
		time.Sleep(25 * time.Millisecond)
		return 502, map[string]any{"code": 1, "msg": "AI 调用失败", "data": map[string]any{"proposals": []any{map[string]any{"id": "pending"}}}}
	})
	decoder := json.NewDecoder(w.Body)
	beats := 0
	result := false
	for {
		var event struct {
			Type     string
			Status   int
			Response map[string]any
		}
		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if event.Type == "heartbeat" {
			beats++
		}
		if event.Type == "result" {
			result = true
			if event.Status != 502 || event.Response["code"] != float64(1) || event.Response["data"] == nil {
				t.Fatalf("error envelope lost: %+v", event)
			}
		}
	}
	if beats == 0 || !result {
		t.Fatalf("heartbeats=%d result=%v", beats, result)
	}
}

func TestConfigCenterStreamCancellationAndPanic(t *testing.T) {
	for _, panics := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		exited := make(chan struct{})
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		ccStreamChat(w, r, time.Millisecond, func() (int, map[string]any) {
			defer close(exited)
			if panics {
				panic("internal detail")
			}
			cancel()
			<-ctx.Done()
			return 504, map[string]any{"code": 1, "msg": "cancelled"}
		})
		cancel()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Fatal("worker leaked")
		}
		if !strings.Contains(w.Body.String(), `"type":"result"`) || strings.Contains(w.Body.String(), "internal detail") {
			t.Fatalf("unexpected result %s", w.Body.String())
		}
	}
}

func TestConfigCatalogFlushesWhileReadingSubquery(t *testing.T) {
	h, mux, admin, _, cleanup := setupCC(t)
	defer cleanup()
	release := make(chan struct{})
	defer close(release)
	h.mux = http.NewServeMux()
	h.mux.HandleFunc("/api/system-config", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-release:
			mux.ServeHTTP(w, r)
		}
	})
	h.mux.Handle("/", mux)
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

	req, err := http.NewRequest(http.MethodGet, gateway.URL+"/api/config-center/catalog?stream=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(admin)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var event struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(res.Body).Decode(&event); err != nil {
		t.Fatalf("did not get a streamed response: %d %v", res.StatusCode, err)
	}
	if event.Type != "progress" || event.Message != "正在读取配置清单…" {
		t.Fatalf("unexpected first event: %+v", event)
	}
}

func TestConfigCatalogStreamRetainsRoleFilteredResult(t *testing.T) {
	h, mux, _, _, cleanup := setupCC(t)
	defer cleanup()
	member := memberCookie(t, h, testMemberOne, "成员一")
	legacy := do(mux, http.MethodGet, "/api/config-center/catalog", "", member)
	if legacy.Code != http.StatusOK {
		t.Fatalf("legacy catalog request: %d %s", legacy.Code, legacy.Body.String())
	}

	res := do(mux, http.MethodGet, "/api/config-center/catalog?stream=1", "", member)
	d := json.NewDecoder(res.Body)
	for {
		var event struct {
			Type     string          `json:"type"`
			Status   int             `json:"status"`
			Response json.RawMessage `json:"response"`
		}
		if err := d.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "result" {
			if event.Status != legacy.Code || string(event.Response) != strings.TrimSpace(legacy.Body.String()) {
				t.Fatalf("stream changed legacy response: %d %s", event.Status, event.Response)
			}
			break
		}
	}
}
