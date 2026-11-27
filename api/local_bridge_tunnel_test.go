package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"ibpc-workbench/service"
)

func TestLocalBridgeLoginPairAndTunnelRPC(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	owner := memberCookie(t, h, testMemberOne, "设备所属用户")
	other := memberCookie(t, h, testMemberTwo, "另一个用户")
	for method, endpoint := range map[string]string{"POST": "pair-token", "GET": "status"} {
		if got := do(mux, method, localBridgePrefix+endpoint, "{}", nil); got.Code != 401 {
			t.Fatalf("anonymous %s: %d", endpoint, got.Code)
		}
	}
	if got := do(mux, "POST", localBridgePrefix+"rpc", `{"op":"ping","project_id":"default"}`, nil); got.Code != 401 {
		t.Fatalf("anonymous RPC: %d", got.Code)
	}
	pair := func() (string, string) {
		t.Helper()
		w := do(mux, "POST", localBridgePrefix+"pair-token", "{}", owner)
		id, token := str(getPath(t, w, "bridge_id")), str(getPath(t, w, "token"))
		if w.Code != 200 || len(id) != 32 || len(token) != 64 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("unexpected pairing response status or credential lengths: %d/%d/%d", w.Code, len(id), len(token))
		}
		return id, token
	}
	id, token := pair()
	data, err := os.ReadFile(filepath.Join(cfg.Server.DataDir, "workbench_store.json"))
	if err != nil || strings.Contains(string(data), token) || !strings.Contains(string(data), id) {
		t.Fatal("pairing credentials were not persisted as hashes")
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	socketURL := "ws" + strings.TrimPrefix(server.URL, "http") + localBridgePrefix + "tunnel"
	dial := func(id, token string) (*websocket.Conn, *http.Response, error) {
		headers := http.Header{}
		headers.Set("X-IBPC-Bridge-ID", id)
		headers.Set("Authorization", "Bearer "+token)
		headers.Set("X-IBPC-Bridge-Name", "Test bridge")
		headers.Set("X-IBPC-Bridge-OS", "linux")
		headers.Set("X-IBPC-Bridge-Arch", "amd64")
		return websocket.DefaultDialer.Dial(socketURL, headers)
	}
	for _, bad := range []string{"", strings.Repeat("0", 64)} {
		conn, resp, err := dial(id, bad)
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != 401 {
			t.Fatalf("invalid credentials upgraded: %v %v", resp, err)
		}
		_ = resp.Body.Close()
	}
	connect := func(id, token string) *websocket.Conn {
		t.Helper()
		conn, _, err := dial(id, token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		return conn
	}
	original := connect(id, token)
	conn := connect(id, token)
	var unused service.LocalBridgeCall
	if err := original.ReadJSON(&unused); err == nil {
		t.Fatal("old connection remained open after reconnect")
	}

	status := func(cookie *http.Cookie, expected int) []service.LocalBridgeStatus {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w := do(mux, "GET", localBridgePrefix+"status", "", cookie)
			var result struct {
				Connected bool                        `json:"connected"`
				Bridges   []service.LocalBridgeStatus `json:"bridges"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Bridges == nil {
				t.Fatalf("invalid status: %d %s", w.Code, w.Body.String())
			}
			if result.Connected == (expected > 0) && len(result.Bridges) == expected {
				return result.Bridges
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected %d online devices", expected)
		return nil
	}
	got := status(owner, 1)[0]
	if got.ID != id || got.Name != "Test bridge" || got.OS != "linux" || got.Arch != "amd64" || got.ConnectedAt.IsZero() {
		t.Fatalf("unexpected bridge metadata: %+v", got)
	}
	status(other, 0)
	secondID, secondToken := pair()
	second := connect(secondID, secondToken)
	if got := status(owner, 2)[0].ID; got != secondID {
		t.Fatalf("wrong latest device: %s", got)
	}
	rpc := func(cookie *http.Cookie, scope, project, bridgeID, op string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"op":%q,"project_id":%q,"bridge_id":%q}`, op, project, bridgeID)
		req := httptest.NewRequest("POST", localBridgePrefix+"rpc", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workbench-Project", scope)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if w := rpc(other, "default", "default", id, "ping"); w.Code != 503 {
		t.Fatalf("another user routed to the device: %d", w.Code)
	}
	if w := rpc(owner, "default", "another", id, "ping"); w.Code != 400 {
		t.Fatalf("mismatched request scope accepted: %d", w.Code)
	}
	if w := rpc(owner, "missing", "missing", id, "ping"); w.Code != 404 {
		t.Fatalf("unauthorized project accepted: %d", w.Code)
	}

	getCall := func(conn *websocket.Conn) service.LocalBridgeCall {
		t.Helper()
		var req service.LocalBridgeCall
		if err := conn.ReadJSON(&req); err != nil || req.ID == "" || req.Project != "default" {
			t.Fatalf("invalid routed request: %+v (%v)", req, err)
		}
		return req
	}
	reply := func(conn *websocket.Conn, req service.LocalBridgeCall) {
		t.Helper()
		result := json.RawMessage(fmt.Sprintf(`{"ok":true,"op":%q}`, req.Op))
		if err := conn.WriteJSON(service.LocalBridgeReply{ID: req.ID, Result: result}); err != nil {
			t.Fatal(err)
		}
	}
	pending := map[string]chan *httptest.ResponseRecorder{}
	for _, op := range []string{"pick_root", "list_roots", "ping"} {
		ch := make(chan *httptest.ResponseRecorder, 1)
		pending[op] = ch
		bridgeID := id
		if op == "ping" {
			bridgeID = ""
		}
		go func() { ch <- rpc(owner, "default", "default", bridgeID, op) }()
	}
	a, b := getCall(conn), getCall(conn)
	reply(conn, b)
	reply(conn, a)
	reply(second, getCall(second))
	for op, ch := range pending {
		select {
		case w := <-ch:
			if w.Code != 200 || getPath(t, w, "op") != op {
				t.Fatalf("%s received wrong response: %d %s", op, w.Code, w.Body.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not complete", op)
		}
	}

	// Dropping a tunnel releases callers while retaining the other device.
	disconnected := make(chan *httptest.ResponseRecorder, 1)
	go func() { disconnected <- rpc(owner, "default", "default", id, "pick_root") }()
	getCall(conn)
	_ = conn.Close()
	select {
	case w := <-disconnected:
		if w.Code != 503 {
			t.Fatalf("disconnect returned %d", w.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not release waiting RPC")
	}
	if got := status(owner, 1)[0].ID; got != secondID {
		t.Fatalf("wrong surviving device: %s", got)
	}
}
