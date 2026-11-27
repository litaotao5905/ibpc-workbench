package main

import (
	"encoding/base64"
	"encoding/json"
	"net"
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

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestHTTPDaemonPairRPCAndOrigins(t *testing.T) {
	b, _ := testBridge(t)
	addr := freeAddr(t)
	origPrompt := confirmPairPrompt
	confirmPairPrompt = func(origin string) bool { return strings.Contains(origin, "localhost") }
	t.Cleanup(func() { confirmPairPrompt = origPrompt })

	done := make(chan error, 1)
	go func() { done <- b.serve(addr) }()
	if err := waitHealth(addr, 3*time.Second); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Timeout: 2 * time.Second}
	health, err := client.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer health.Body.Close()
	var healthBody map[string]any
	if err := json.NewDecoder(health.Body).Decode(&healthBody); err != nil || healthBody["ok"] != true {
		t.Fatalf("health: %v %v", healthBody, err)
	}
	if _, ok := healthBody["token"]; ok {
		t.Fatal("health must not expose token")
	}

	forbidden, err := http.NewRequest(http.MethodPost, "http://"+addr+"/pair", nil)
	if err != nil {
		t.Fatal(err)
	}
	forbidden.Header.Set("Origin", "https://evil.example")
	resp, err := client.Do(forbidden)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("pair foreign origin: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	pairReq, err := http.NewRequest(http.MethodPost, "http://"+addr+"/pair", nil)
	if err != nil {
		t.Fatal(err)
	}
	pairReq.Header.Set("Origin", "http://localhost:18080")
	resp, err = client.Do(pairReq)
	if err != nil {
		t.Fatal(err)
	}
	var pairBody map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&pairBody); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	token, _ := pairBody["token"].(string)
	if resp.StatusCode != 200 || pairBody["ok"] != true || !validTokenPattern.MatchString(token) {
		t.Fatalf("pair: %d %v", resp.StatusCode, pairBody)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:18080" {
		t.Fatalf("missing CORS origin: %v", resp.Header)
	}

	unauthorized, err := http.NewRequest(http.MethodPost, "http://"+addr+"/rpc", strings.NewReader(`{"op":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	unauthorized.Header.Set("Origin", "http://localhost:18080")
	unauthorized.Header.Set("Content-Type", "application/json")
	unauthorized.Header.Set(tokenHeader, "00")
	resp, err = client.Do(unauthorized)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rpc unauthorized: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	rpc, err := http.NewRequest(http.MethodPost, "http://"+addr+"/rpc", strings.NewReader(`{"op":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	rpc.Header.Set("Origin", "http://localhost:18080")
	rpc.Header.Set("Content-Type", "application/json")
	rpc.Header.Set(tokenHeader, token)
	resp, err = client.Do(rpc)
	if err != nil {
		t.Fatal(err)
	}
	var rpcBody map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&rpcBody); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || rpcBody["ok"] != true {
		t.Fatalf("rpc ping: %d %v", resp.StatusCode, rpcBody)
	}

	options, err := http.NewRequest(http.MethodOptions, "http://"+addr+"/rpc", nil)
	if err != nil {
		t.Fatal(err)
	}
	options.Header.Set("Origin", "http://127.0.0.1:9")
	options.Header.Set("Access-Control-Request-Private-Network", "true")
	resp, err = client.Do(options)
	if err != nil || resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("options: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	if err := requestShutdown(addr, token); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down")
	}
}

func TestInstallAndUninstall(t *testing.T) {
	b, root := testBridge(t)
	for _, platform := range []string{"darwin", "linux"} {
		source := filepath.Join(root, "source-"+platform)
		if err := os.WriteFile(source, []byte("binary"), 0700); err != nil {
			t.Fatal(err)
		}
		paths := installPaths(platform, b.home, "")
		token := strings.Repeat("ab", 32)
		if err := paths.install(b, source, "http://localhost:18080", token, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(paths.binary); err != nil {
			t.Fatal(err)
		}
		cfg, err := b.loadDaemon()
		if err != nil || len(cfg.Tokens) != 1 || cfg.Tokens[0] != token || len(cfg.Origins) != 1 {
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

func TestNormalizeOrigin(t *testing.T) {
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
		got, ok := normalizeOrigin(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("normalizeOrigin(%q)=%q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if !builtinOriginAllowed("http://localhost:9") || builtinOriginAllowed("http://192.168.3.171:9") {
		t.Fatal("builtin origin port rules mismatch")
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

func TestHTTPBridgeShutdownAndPairConcurrency(t *testing.T) {
	b, _ := testBridge(t)
	if err := b.updateDaemon(func(cfg *daemonConfig) error {
		cfg.Tokens = []string{"0123456789abcdef0123456789abcdef"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := &httpBridge{bridge: b, shutdown: make(chan struct{})}

	// Browser Origin must be rejected on /shutdown even with valid token
	reqBrowser := httptest.NewRequest(http.MethodPost, "/shutdown", nil)
	reqBrowser.Header.Set("Origin", "http://localhost:18081")
	reqBrowser.Header.Set(tokenHeader, "0123456789abcdef0123456789abcdef")
	w := httptest.NewRecorder()
	h.handleShutdown(w, reqBrowser)
	if w.Code != http.StatusForbidden {
		t.Fatalf("browser shutdown status = %d, want 403", w.Code)
	}

	// Concurrent /pair must fail fast with 409 instead of stacking OS dialogs
	h.pairing.Lock()
	h.isPair = true
	h.pairing.Unlock()
	reqPair := httptest.NewRequest(http.MethodPost, "/pair", nil)
	reqPair.Header.Set("Origin", "http://localhost:18081")
	w2 := httptest.NewRecorder()
	h.handlePair(w2, reqPair)
	if w2.Code != http.StatusConflict {
		t.Fatalf("concurrent pair status = %d, want 409", w2.Code)
	}
	h.pairing.Lock()
	h.isPair = false
	h.pairing.Unlock()

	// Non-browser local /shutdown with valid token succeeds
	reqLocal := httptest.NewRequest(http.MethodPost, "/shutdown", nil)
	reqLocal.Header.Set(tokenHeader, "0123456789abcdef0123456789abcdef")
	w3 := httptest.NewRecorder()
	h.handleShutdown(w3, reqLocal)
	if w3.Code != http.StatusOK {
		t.Fatalf("local shutdown status = %d, want 200", w3.Code)
	}
}
