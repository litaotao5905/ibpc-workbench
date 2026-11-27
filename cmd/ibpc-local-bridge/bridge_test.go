package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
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

func TestNativeMessagingFrames(t *testing.T) {
	var frames bytes.Buffer
	for _, op := range []string{"ping", "list_roots"} {
		if err := writeMessage(&frames, response{"op": op, "project_id": "a"}); err != nil {
			t.Fatal(err)
		}
	}
	size := binary.LittleEndian.Uint32(frames.Bytes()[:4])
	if int(size) != len(`{"op":"ping","project_id":"a"}`) {
		t.Fatalf("unexpected prefix %d", size)
	}
	for _, op := range []string{"ping", "list_roots"} {
		req, err := readMessage(&frames)
		if err != nil || req.Op != op || req.Project != "a" {
			t.Fatalf("unexpected decoded request: %v %v", req, err)
		}
	}
	if _, err := readMessage(&frames); err != io.EOF {
		t.Fatalf("expected EOF: %v", err)
	}
	for _, size := range []uint32{0, maxMessage + 1, 4} {
		_ = binary.Write(&frames, binary.LittleEndian, size)
		if _, err := readMessage(&frames); err == nil {
			t.Fatalf("accepted invalid or truncated frame of size %d", size)
		}
	}
}

func TestInstallAndUninstall(t *testing.T) {
	b, root := testBridge(t)
	for _, platform := range []string{"darwin", "linux"} {
		source := filepath.Join(root, "source")
		if err := os.WriteFile(source, []byte("binary"), 0700); err != nil {
			t.Fatal(err)
		}
		paths := installPaths(platform, b.home, "")
		if err := paths.install(source, "invalid"); err == nil {
			t.Fatal("accepted invalid extension ID")
		}
		if err := paths.install(source, extensionID); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(paths.manifests[0])
		if err != nil {
			t.Fatal(err)
		}
		var spec manifest
		if err := json.Unmarshal(data, &spec); err != nil || spec.Path != paths.binary || spec.Name != hostName ||
			spec.Type != "stdio" || !reflect.DeepEqual(spec.Origins, []string{"chrome-extension://" + extensionID + "/"}) {
			t.Fatalf("unexpected manifest: %s, %v", data, err)
		}
		if !b.checkConfig() {
			t.Fatal("config not writable")
		}
		if err := paths.uninstall(source); err != nil {
			t.Fatal(err)
		}
		for _, removed := range []string{paths.binary, paths.manifests[0]} {
			if _, err := os.Stat(removed); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be removed: %v", removed, err)
			}
		}
		if _, err := os.Stat(source); err != nil {
			t.Fatal(err)
		}
	}
	windows := installPaths("windows", b.home, root)
	if filepath.Dir(windows.binary) != filepath.Join(root, "iBPCBridge") ||
		windows.registry != `HKCU\Software\Google\Chrome\NativeMessagingHosts\com.ibpc.workbench.bridge` {
		t.Fatalf("unexpected Windows install paths: %+v", windows)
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
