package main

import (
	"context"
	"encoding/base64"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testBridge(t *testing.T) (bridge, string) {
	t.Helper()
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, root := filepath.Join(temp, "home"), filepath.Join(temp, "workspace")
	for _, dir := range []string{home, root, filepath.Join(home, ".ssh", "nested")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return bridge{home, filepath.Join(home, ".config", "ibpc-local-bridge", "roots.json")}, root
}

func TestRootSafety(t *testing.T) {
	b, root := testBridge(t)
	for _, path := range []string{filepath.VolumeName(root) + string(os.PathSeparator), b.home, filepath.Dir(b.home), filepath.Join(b.home, ".ssh"), filepath.Join(b.home, ".ssh", "nested")} {
		if _, err := b.addRoot("project", path); err != errUnsafe {
			t.Errorf("addRoot(%q) error = %v", path, err)
		}
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{"/Users", "/System", "/home"} {
			if err := b.checkRoot(path); err != errUnsafe {
				t.Errorf("checkRoot(%q) error = %v", path, err)
			}
		}
	}
	registered, err := b.addRoot("project", root)
	if err != nil {
		t.Fatal(err)
	}
	item := savedRoot{registered.ID, root}
	outside := filepath.Join(filepath.Dir(root), "workspace-other")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Log("Windows symlink creation requires local privileges")
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "escape.txt")); err == nil {
		got := b.handle(request{Op: "read_file", Root: item.ID, Path: "escape.txt"})
		if got["code"] != "UNSAFE_PATH" {
			t.Fatalf("symlink to external file returned: %v", got)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	for _, path := range []string{"../workspace-other", "a/../b", "/etc", "escape"} {
		for _, op := range []string{"list_dir", "read_file"} {
			if got := b.handle(request{Op: op, Root: item.ID, Path: path}); got["ok"] != false {
				t.Errorf("%s(%q) succeeded: %v", op, path, got)
			}
		}
	}
	if got := b.handle(request{Op: "list_dir", Project: "other", Root: item.ID}); got["ok"] != false {
		t.Fatalf("other project accessed root: %v", got)
	}
}

func TestListAndRead(t *testing.T) {
	b, root := testBridge(t)
	for _, name := range []string{"z-folder", "a-folder", ".git", "node_modules"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"b.txt", "a.txt", ".DS_Store"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("abcdef"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	item := savedRoot{"test", root}
	entries, err := b.listDir(item, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	if !reflect.DeepEqual(names, []string{"a-folder", "z-folder", "a.txt", "b.txt"}) {
		t.Fatalf("unexpected listing: %v", entries)
	}
	for _, tc := range []struct {
		offset int64
		limit  int
		want   string
		eof    bool
	}{{0, 2, "ab", false}, {2, 3, "cde", false}, {5, maxChunk + 1, "f", true}, {6, 1, "", true}} {
		got, err := b.readFile(item, request{Path: "a.txt", Offset: tc.offset, Limit: tc.limit})
		if err != nil || got["chunk_b64"] != base64.StdEncoding.EncodeToString([]byte(tc.want)) || got["eof"] != tc.eof || got["size"] != int64(6) {
			t.Fatalf("unexpected chunk at %d: %v %v", tc.offset, got, err)
		}
	}
	large := filepath.Join(root, "large")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, maxFile); err != nil {
		t.Fatal(err)
	}
	got, err := b.readFile(item, request{Path: "large", Limit: maxChunk + 1})
	if err != nil || got["eof"] != false {
		t.Fatalf("unexpected limit response %v", err)
	}
	chunk, err := base64.StdEncoding.DecodeString(got["chunk_b64"].(string))
	if err != nil || len(chunk) != maxChunk {
		t.Fatalf("decoded %d bytes, err %v", len(chunk), err)
	}
	if err := os.Truncate(large, maxFile+1); err != nil {
		t.Fatal(err)
	}
	if got, err := b.readFile(item, request{Path: "large"}); err != nil || got["code"] != "FILE_TOO_LARGE" {
		t.Fatalf("oversize reply: %v %v", got, err)
	}
}

func TestInstallAndUninstall(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // Keep autostart commands isolated from the user session.
	b, root := testBridge(t)
	for _, platform := range []string{"darwin", "linux"} {
		source := filepath.Join(root, "source-"+platform)
		if err := os.WriteFile(source, []byte("binary"), 0700); err != nil {
			t.Fatal(err)
		}
		paths := installPaths(platform, b.home, "")
		token := strings.Repeat("ab", 32)
		target := tunnelTarget{"http://localhost:18080", strings.Repeat("cd", 16), token}
		if err := paths.install(b, source, target, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(paths.binary); err != nil {
			t.Fatal(err)
		}
		cfg, err := b.loadDaemon()
		if err != nil || len(cfg.Tunnels) != 1 || cfg.Tunnels[0] != target {
			t.Fatalf("daemon.json: %+v %v", cfg, err)
		}
		if platform == "linux" {
			if err := paths.writeLinuxAutostart(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(paths.systemdUnit); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(paths.desktopEntry); err != nil {
				t.Fatal(err)
			}
		}
		if platform == "darwin" {
			if err := paths.writeLaunchAgent(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(paths.launchAgent)
			if err != nil || !strings.Contains(string(data), "serve") || !strings.Contains(string(data), "KeepAlive") {
				t.Fatalf("launch agent: %s %v", data, err)
			}
		}
		if !b.checkConfig() {
			t.Fatal("config not writable")
		}
		rootsPath := b.config
		if err := os.MkdirAll(filepath.Dir(rootsPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rootsPath, []byte(`{"demo":[{"id":"1","path":"/tmp"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := paths.uninstall(b, source); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(paths.binary); !os.IsNotExist(err) {
			t.Fatalf("expected binary removed: %v", err)
		}
		if _, err := os.Stat(b.daemonPath()); !os.IsNotExist(err) {
			t.Fatalf("expected daemon.json removed: %v", err)
		}
		if _, err := os.Stat(rootsPath); err != nil {
			t.Fatal("roots.json must be preserved")
		}
		if _, err := os.Stat(source); err != nil {
			t.Fatal(err)
		}
	}
	windows := installPaths("windows", b.home, root)
	if filepath.Dir(windows.binary) != filepath.Join(root, "iBPCBridge") ||
		windows.runKey != `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` ||
		windows.runValue != "iBPCWorkspaceBridge" {
		t.Fatalf("unexpected Windows install paths: %+v", windows)
	}
}

func TestNormalizeServer(t *testing.T) {
	for _, tc := range []struct {
		in   string
		ok   bool
		want string
	}{
		{"http://localhost:18080", true, "http://localhost:18080"},
		{"https://127.0.0.1", true, "https://127.0.0.1"},
		{"http://192.168.3.171:18081", true, "http://192.168.3.171:18081"},
		{"http://224g1j6892.zicp.fun:18080", true, "http://224g1j6892.zicp.fun:18080"},
		{"http://evil.com/path", false, ""},
		{"http://evil.com?x=1", false, ""},
		{"chrome-extension://abc", false, ""},
	} {
		got, ok := normalizeServer(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("normalizeServer(%q)=%q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}

}

func TestOpenFile(t *testing.T) {
	b, root := testBridge(t)
	registered, err := b.addRoot("project", root)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "slides.pptx")
	if err := os.WriteFile(file, []byte("deck"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}

	var opened []string
	orig := launchLocalFile
	launchLocalFile = func(target string) error {
		opened = append(opened, target)
		return nil
	}
	t.Cleanup(func() { launchLocalFile = orig })

	got := b.handle(request{Op: "open_file", Project: "project", Root: registered.ID, Path: "slides.pptx"})
	if got["ok"] != true {
		t.Fatalf("open_file failed: %v", got)
	}
	if len(opened) != 1 || opened[0] != file {
		t.Fatalf("launchLocalFile got %v, want [%q]", opened, file)
	}

	for _, tc := range []struct {
		path string
		code string
	}{
		{"../outside.txt", "UNSAFE_PATH"},
		{"subdir", "BRIDGE_ERROR"},
		{"missing.pptx", "NOT_FOUND"},
	} {
		opened = nil
		reply := b.handle(request{Op: "open_file", Project: "project", Root: registered.ID, Path: tc.path})
		if reply["ok"] != false || reply["code"] != tc.code {
			t.Errorf("open_file(%q) = %v, want code %s", tc.path, reply, tc.code)
		}
		if len(opened) != 0 {
			t.Errorf("open_file(%q) launched %v", tc.path, opened)
		}
	}
}

func TestConcurrentRootUpdatesAndRemoval(t *testing.T) {
	b, root := testBridge(t)
	var wg sync.WaitGroup
	for _, pid := range []string{"alpha", "beta"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.addRoot(pid, root); err != nil {
				t.Errorf("%s: %v", pid, err)
			}
		}()
	}
	wg.Wait()
	items, err := b.rootsFromDisk()
	if err != nil || len(items["alpha"]) != 1 || len(items["beta"]) != 1 {
		t.Fatalf("persisted roots: %v %v", items, err)
	}
	id := items["alpha"][0].ID
	if err := b.removeRoot("beta", id); err != nil {
		t.Fatal(err)
	}
	if got := b.handle(request{Op: "list_roots", Project: "alpha"}); len(got["roots"].([]rootInfo)) != 1 {
		t.Fatalf("cross-project removal: %v", got)
	}
	if err := b.removeRoot("alpha", id); err != nil {
		t.Fatal(err)
	}
	if got := b.handle(request{Op: "list_roots", Project: "alpha"}); len(got["roots"].([]rootInfo)) != 0 {
		t.Fatalf("root still associated: %v", got)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelConfigKeepsSeparateWorkbenchPorts(t *testing.T) {
	b, _ := testBridge(t)
	one := tunnelTarget{"http://localhost:18080", strings.Repeat("a", 32), strings.Repeat("b", 64)}
	two := tunnelTarget{"http://localhost:18081", strings.Repeat("c", 32), strings.Repeat("d", 64)}
	replacement := tunnelTarget{"http://LOCALHOST:18080", strings.Repeat("e", 32), strings.Repeat("f", 64)}
	for _, target := range []tunnelTarget{one, two, replacement} {
		if err := b.persistInstallOptions(target); err != nil {
			t.Fatal(err)
		}
	}
	replacement.ServerURL = one.ServerURL
	cfg, err := b.loadDaemon()
	if err != nil || !reflect.DeepEqual(cfg.Tunnels, []tunnelTarget{replacement, two}) {
		t.Fatalf("expected both workbench configurations, got %d (%v)", len(cfg.Tunnels), err)
	}
	info, err := os.Stat(b.daemonPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("daemon.json mode: %o", info.Mode().Perm())
	}
	if got := bridgeSocketURL("https://example.com:18081"); got != "wss://example.com:18081/api/workspace/local-bridge/tunnel" {
		t.Fatalf("unexpected secure tunnel URL %q", got)
	}
}

func TestDaemonConnectsTwoWorkbenchTunnelsAndStops(t *testing.T) {
	b, root := testBridge(t)
	entry, err := b.addRoot("demo", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	conns := make(chan *websocket.Conn, 4)
	start := func(id, token string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/workspace/local-bridge/tunnel" || r.Header.Get("X-IBPC-Bridge-ID") != id ||
				r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-IBPC-Bridge-OS") != runtime.GOOS {
				t.Error("missing tunnel credentials or metadata")
				http.Error(w, "invalid", 401)
				return
			}
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			conns <- conn
		}))
		t.Cleanup(server.Close)
		if err := b.persistInstallOptions(tunnelTarget{server.URL, id, token}); err != nil {
			t.Fatal(err)
		}
		return server
	}
	start(strings.Repeat("a", 32), strings.Repeat("b", 64))
	start(strings.Repeat("c", 32), strings.Repeat("d", 64))
	done := make(chan error, 1)
	go func() { done <- b.serve() }()
	t.Cleanup(func() { _ = b.stopDaemon() })
	if err := b.waitDaemon(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	var sockets []*websocket.Conn
	for range 2 {
		select {
		case conn := <-conns:
			defer conn.Close()
			sockets = append(sockets, conn)
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			for _, req := range []map[string]any{
				{"req_id": "1", "op": "list_roots", "project_id": "demo"},
				{"req_id": "2", "op": "read_file", "project_id": "demo", "root_id": entry.ID, "rel_path": "file.txt"},
			} {
				if err := conn.WriteJSON(req); err != nil {
					t.Fatal(err)
				}
			}
			results := make(map[string]response)
			for range 2 {
				var reply struct {
					ID     string   `json:"req_id"`
					Result response `json:"result"`
				}
				if err := conn.ReadJSON(&reply); err != nil {
					t.Fatal(err)
				}
				results[reply.ID] = reply.Result
			}
			if results["1"]["ok"] != true || results["2"]["chunk_b64"] != "aGVsbG8=" {
				t.Fatalf("unexpected RPC results: %#v", results)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("tunnel did not connect")
		}
	}
	_ = sockets[0].Close()
	select {
	case replacement := <-conns:
		defer replacement.Close()
	case <-time.After(4 * time.Second):
		t.Fatal("disconnected tunnel did not reconnect")
	}
	if err := b.stopDaemon(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not stop")
	}
	if b.runningPID() != 0 {
		t.Fatal("daemon still reported alive")
	}
}

func TestTunnelPickerDoesNotBlockOtherCalls(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses a test zenity executable")
	}
	b, _ := testBridge(t)
	bin := t.TempDir()
	marker := filepath.Join(bin, "picker-started")
	if err := os.WriteFile(filepath.Join(bin, "zenity"), []byte("#!/bin/sh\n: > \"$TEST_BRIDGE_PICKER_MARKER\"\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TEST_BRIDGE_PICKER_MARKER", marker)
	socket := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		socket <- conn
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- b.connectTarget(ctx, tunnelTarget{ServerURL: server.URL}) }()
	var conn *websocket.Conn
	select {
	case conn = <-socket:
		defer conn.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel did not connect")
	}
	if err := conn.WriteJSON(map[string]string{"req_id": "picker", "op": "pick_root", "project_id": "demo"}); err != nil {
		t.Fatal(err)
	}
	pickerDeadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(pickerDeadline) {
			t.Fatal("local picker did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := conn.WriteJSON(map[string]string{"req_id": "ping", "op": "ping"}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var reply struct {
		ID     string   `json:"req_id"`
		Result response `json:"result"`
	}
	if err := conn.ReadJSON(&reply); err != nil || reply.ID != "ping" || reply.Result["ok"] != true {
		t.Fatalf("pending picker blocked ping: %+v (%v)", reply, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("closing the tunnel did not cancel the local picker")
	}
}
