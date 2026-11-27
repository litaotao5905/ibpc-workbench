package piagent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResetRestartsSidecarWithProxyEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dist", "index.js"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	node := `#!/bin/sh
{
    echo "HTTP_PROXY=$HTTP_PROXY"
    echo "HTTPS_PROXY=$HTTPS_PROXY"
    echo "http_proxy=$http_proxy"
    echo "https_proxy=$https_proxy"
    echo "NO_PROXY=$NO_PROXY"
    echo "no_proxy=$no_proxy"
    echo "NODE_USE_ENV_PROXY=$NODE_USE_ENV_PROXY"
} > "$PROXY_TEST_ENV"
echo 'PI_SIDECAR_READY {"port":12345}'
exec sleep 60
`
	if err := os.WriteFile(filepath.Join(dir, "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "env")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PI_PACKAGE_ROOT", dir)
	t.Setenv("PROXY_TEST_ENV", out)
	t.Setenv("HTTP_PROXY", "http://inherited.example")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "http://lowercase.example")
	t.Setenv("https_proxy", "http://lowercase.example")
	t.Setenv("NO_PROXY", "inherited.example")
	t.Setenv("no_proxy", "lowercase.example")
	t.Setenv("NODE_USE_ENV_PROXY", "0")

	r, err := NewRunner(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown()
	checkEnv := func(want ...string) {
		t.Helper()
		if _, _, _, err := r.ensureSidecar(context.Background()); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range want {
			if !strings.Contains("\n"+string(raw), "\n"+entry+"\n") {
				t.Errorf("missing %q from:\n%s", entry, raw)
			}
		}
	}
	checkEnv("HTTP_PROXY=http://inherited.example", "NO_PROXY=inherited.example", "NODE_USE_ENV_PROXY=1")
	process := r.cmd.Process
	r.SetProxy(true, "http://custom.example:8080", "model.example")
	r.Reset()
	if err := process.Kill(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("old process was not reaped: %v", err)
	}
	checkEnv("HTTP_PROXY=http://custom.example:8080", "HTTPS_PROXY=http://custom.example:8080",
		"http_proxy=", "https_proxy=", "no_proxy=", "NO_PROXY=127.0.0.1,localhost,model.example", "NODE_USE_ENV_PROXY=1")
	r.SetProxy(false, "", "")
	r.Reset()
	checkEnv("HTTP_PROXY=http://inherited.example", "http_proxy=http://lowercase.example", "NO_PROXY=inherited.example", "NODE_USE_ENV_PROXY=1")
}

// Exercise Node's real HTTP stack as well as the process lifecycle fixture.
func TestNodeProxyEnvironmentRoutesFetchAndBypassesLoopback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	help, err := exec.Command(node, "--help").Output()
	if err != nil || !strings.Contains(string(help), "--use-env-proxy") {
		t.Skip("Node.js lacks native environment proxy support")
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect {
			if !req.URL.IsAbs() || req.URL.Hostname() != "model.invalid" {
				t.Errorf("unexpected proxied request: %s", req.URL)
			}
			fmt.Fprint(w, "proxied")
			return
		}
		if req.Host != "model.invalid:80" {
			t.Errorf("unexpected CONNECT target: %s", req.Host)
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
		if err := rw.Flush(); err != nil {
			t.Error(err)
			return
		}
		if _, err := http.ReadRequest(rw.Reader); err != nil {
			t.Error(err)
			return
		}
		fmt.Fprint(rw, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\n\r\nproxied")
		if err := rw.Flush(); err != nil {
			t.Error(err)
		}
	}))
	defer proxy.Close()
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, "direct")
	}))
	defer callback.Close()
	var r Runner
	r.SetProxy(true, proxy.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", `
const external = await fetch("http://model.invalid");
const local = await fetch(process.argv[1]);
console.log(await external.text(), await local.text());
`, callback.URL)
	cmd.Env = r.sidecarEnv(os.Environ())
	combined, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(combined), "proxied direct") {
		t.Fatalf("unexpected Node routing: %s (%v)", combined, err)
	}
}

// Load the embedded sidecar with a fake Pi package so the test can distinguish
// its configured fetch from Node's fetch without a Pi installation or DNS.
func TestSidecarFetchUsesPiDispatcherAndNoProxy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	dir := t.TempDir()
	files := map[string]string{
		"package.json":  `{"type":"module"}`,
		"dist/index.js": "",
		"node_modules/@earendil-works/pi-ai/dist/index.js": "",
		"server.mjs": string(sidecarScript),
		"node_modules/undici/index.js": `
exports.Agent = class {
  dispatch({ origin }) { return "direct " + origin; }
};
exports.getGlobalDispatcher = () => ({
  dispatch({ origin }) { return "proxy " + origin; },
});
`,
		"dist/core/http-dispatcher.js": `
export function configureHttpDispatcher() {
  globalThis.fetch = (input, { dispatcher }) => {
    const origin = new URL(input.url ?? input).origin;
    return new Response(dispatcher.dispatch({ origin }));
  };
}
`,
	}
	for name, content := range files {
		filename := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", `
import assert from "node:assert/strict";
await import("./server.mjs");
for (const [url, route] of [
  ["http://model.invalid", "proxy"],
  ["https://model.invalid", "proxy"],
  ["http://192.168.0.0", "direct"],
  ["http://192.168.255.255", "direct"],
  ["http://192.169.0.1", "proxy"],
  ["http://10.255.255.255", "direct"],
  ["http://172.31.255.255", "direct"],
  ["http://172.32.0.0", "proxy"],
  ["https://api.feishu.cn", "direct"],
  ["https://feishu.cn", "proxy"],
  ["https://notfeishu.cn", "proxy"],
  ["https://internal.example", "direct"],
  ["https://port.example:8443", "direct"],
  ["https://port.example", "proxy"],
  ["http://localhost:8080", "direct"],
  ["http://127.0.0.1", "direct"],
  ["http://[::1]", "direct"],
  ["http://198.51.100.1", "proxy"],
]) {
  const input = new URL(url);
  assert.equal(await (await fetch(input)).text(), route + " " + input.origin);
}
const request = new Request("http://192.168.20.30");
assert.equal(await (await fetch(request, {
  dispatcher: { dispatch: () => "explicit" },
})).text(), "explicit");
process.exit(0);
`)
	cmd.Dir = dir
	var r Runner
	r.SetProxy(true, "http://proxy.invalid:8080",
		"192.168.0.0/16,10.0.0.0/8,172.16.0.0/12,.feishu.cn,internal.example,port.example:8443,198.51.100.0/33")
	cmd.Env = append(r.sidecarEnv(os.Environ()), "PI_PACKAGE_ROOT="+dir, "PI_SIDECAR_TOKEN=test")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sidecar fetch routing failed: %v\n%s", err, output)
	}

	cmd = exec.CommandContext(ctx, node, "--input-type=module", "-e", `
import assert from "node:assert/strict";
await import("./server.mjs");
assert.equal(await (await fetch("https://model.invalid")).text(), "direct https://model.invalid");
process.exit(0);
`)
	cmd.Dir = dir
	r.SetProxy(true, "http://proxy.invalid:8080", "*")
	cmd.Env = append(r.sidecarEnv(os.Environ()), "PI_PACKAGE_ROOT="+dir, "PI_SIDECAR_TOKEN=test")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sidecar wildcard bypass failed: %v\n%s", err, output)
	}
}

func TestCancellationDuringSidecarHealthProbe(t *testing.T) {
	dir := t.TempDir()
	r, err := NewRunner(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown()
	// Start a real child so a reset would also invalidate the following call.
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dist", "index.js"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_PACKAGE_ROOT", dir)
	r.scriptPath = filepath.Join(dir, "healthy.mjs")
	if err := os.WriteFile(r.scriptPath, []byte(`import http from 'node:http';
const server=http.createServer((req,res)=>res.end('ok'));
server.listen(0,'127.0.0.1',()=>console.log('PI_SIDECAR_READY '+JSON.stringify({port:server.address().port})));
`), 0600); err != nil {
		t.Fatal(err)
	}
	original, token, _, err := r.ensureSidecar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	child := r.cmd
	started, release := make(chan struct{}), make(chan struct{})
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { close(started); <-release }))
	defer probe.Close()
	r.sidecarURL = probe.URL
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, _, _, err := r.ensureSidecar(ctx); result <- err }()
	<-started
	cancel()
	close(release)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("caller error = %v", err)
	}
	if r.cmd != child {
		t.Fatal("cancelled caller reset shared sidecar")
	}
	r.sidecarURL = original
	_, again, _, err := r.ensureSidecar(context.Background())
	if err != nil || again != token || r.cmd != child {
		t.Fatalf("next caller lost shared process: %v", err)
	}
}
