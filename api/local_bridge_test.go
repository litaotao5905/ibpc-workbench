package api

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestLocalBridgeIcon(t *testing.T) {
	mux := http.NewServeMux()
	registerLocalBridgeRoutes(mux, nil, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", localBridgePrefix+"icon.png", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("icon response: %d %v", w.Code, w.Header())
	}
	icon, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
	if err != nil || icon.Width != 128 || icon.Height != 128 {
		t.Fatalf("icon dimensions: %+v (%v)", icon, err)
	}
}

func TestLocalBridgeInstallers(t *testing.T) {
	mux := http.NewServeMux()
	registerLocalBridgeRoutes(mux, nil, nil)
	server := "http://localhost:18080"
	id := strings.Repeat("cd", 16)
	token := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name     string
		contains []string
		absent   []string
	}{
		{"install.sh", []string{"#!/usr/bin/env bash", "uname -m", "curl --noproxy '*' -fsS", "binary?os=$os&arch=$arch",
			`"$bin" install`, "--server", "--bridge-id", "--token", "server='" + server + "'", "bridge_id='" + id + "'", "token='" + token + "'"},
			[]string{"extension.zip", "chrome://extensions", "pbcopy", "setup_ext"}},
		{"install.ps1", []string{"Invoke-WebRequest", "binary?os=windows&arch=$Arch", "& $Download @InstallArgs",
			"$Server = '" + server + "'", "$BridgeID = '" + id + "'", "$Token = '" + token + "'", "--server", "--bridge-id", "--token"},
			[]string{"extension.zip", "chrome://extensions", "Expand-Archive", "Set-Clipboard"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://localhost:18080"+localBridgePrefix+tc.name+"?server="+server+"&bridge_id="+id+"&token="+token, nil)
			req.Header.Set("X-Forwarded-Proto", "https")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != 200 || w.Header().Get("Content-Disposition") != "attachment; filename="+tc.name {
				t.Fatalf("response: %d %v", w.Code, w.Header())
			}
			body := w.Body.String()
			if !strings.Contains(body, "https://localhost:18080"+localBridgePrefix) {
				t.Errorf("missing base URL")
			}
			for _, substr := range tc.contains {
				if !strings.Contains(body, substr) {
					t.Errorf("missing %q", substr)
				}
			}
			for _, substr := range tc.absent {
				if strings.Contains(body, substr) {
					t.Errorf("unexpected %q", substr)
				}
			}
		})
	}

	req := httptest.NewRequest("GET", localBridgePrefix+"install.sh", nil)
	req.Host = "local'bad"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("unsafe host returned %d", w.Code)
	}

	for _, bad := range []string{
		"",
		"?server=javascript:alert(1)&bridge_id=" + id + "&token=" + token,
		"?server=http://evil.com/path&bridge_id=" + id + "&token=" + token,
		"?server=" + server + "&bridge_id=invalid&token=" + token,
		"?server=" + server + "&bridge_id=" + id + "&token=ZZZ",
		"?server=" + server + "&bridge_id=" + id + "&token=abcd",
	} {
		for _, name := range []string{"install.sh", "install.ps1"} {
			req := httptest.NewRequest("GET", "http://localhost:18080"+localBridgePrefix+name+bad, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != 400 {
				t.Fatalf("%s%s returned %d", name, bad, w.Code)
			}
		}
	}
}

func TestLocalBridgeBinary(t *testing.T) {
	mux := http.NewServeMux()
	linux := "ibpc-local-bridge-linux-amd64"
	windows := "ibpc-local-bridge-windows-arm64.exe"
	registerLocalBridgeRoutes(mux, fstest.MapFS{linux: {Data: []byte("embedded")}},
		fstest.MapFS{linux: {Data: []byte("disk")}, windows: {Data: []byte("disk-exe")}})
	for _, tc := range []struct {
		query, want, name string
		status            int
	}{
		{"?os=linux&arch=amd64", "embedded", linux, 200},
		{"?os=windows&arch=arm64", "disk-exe", windows, 200},
		{"?os=darwin&arch=arm64", "scripts/build-local-bridge.sh", "", 404},
		{"?os=../../&arch=amd64", "INVALID_PLATFORM", "", 400},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", localBridgePrefix+"binary"+tc.query, nil))
		body, err := io.ReadAll(w.Result().Body)
		if err != nil || w.Code != tc.status || !bytes.Contains(body, []byte(tc.want)) {
			t.Fatalf("binary%s: %d %s %v", tc.query, w.Code, body, err)
		}
		if tc.name != "" && w.Header().Get("Content-Disposition") != "attachment; filename="+tc.name {
			t.Fatalf("binary%s returned wrong filename: %v", tc.query, w.Header())
		}
	}
}

func TestLocalBridgeExtensionZIPRemoved(t *testing.T) {
	mux := http.NewServeMux()
	registerLocalBridgeRoutes(mux, nil, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", localBridgePrefix+"extension.zip", nil))
	if w.Code != 404 {
		t.Fatalf("extension.zip should be removed, got %d", w.Code)
	}
	var payload map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &payload)
}
