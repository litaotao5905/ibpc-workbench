package api

import (
	"archive/zip"
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"ibpc-workbench/internal/bridgeidentity"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestLocalBridgeExtensionZIP(t *testing.T) {
	mux := http.NewServeMux()
	registerLocalBridgeRoutes(mux, nil, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", localBridgePrefix+"extension.zip", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("ZIP response: %d %v", w.Code, w.Header())
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range z.File {
		names = append(names, file.Name)
	}
	if !slices.Equal(names, []string{"content.js", "manifest.json", "sw.js"}) {
		t.Fatalf("ZIP entries: %v", names)
	}
	file, err := z.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var manifest struct {
		Version     int      `json:"manifest_version"`
		Key         string   `json:"key"`
		Permissions []string `json:"permissions"`
	}
	if err := json.NewDecoder(file).Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != 3 || !slices.Equal(manifest.Permissions, []string{"nativeMessaging"}) {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	der, err := base64.StdEncoding.DecodeString(manifest.Key)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok || rsaKey.N.BitLen() != 2048 {
		t.Fatal("manifest does not have an RSA-2048 public key")
	}
	hash := sha256.Sum256(der)
	var id strings.Builder
	for _, b := range hash[:16] {
		id.WriteByte('a' + b>>4)
		id.WriteByte('a' + b&15)
	}
	if id.String() != bridgeidentity.ExtensionID {
		t.Fatalf("extension ID %s does not match native host", id.String())
	}
}

func TestLocalBridgeInstallers(t *testing.T) {
	mux := http.NewServeMux()
	registerLocalBridgeRoutes(mux, nil, nil)
	for _, tc := range []struct {
		name     string
		contains []string
	}{
		{"install.sh", []string{"#!/usr/bin/env bash", "uname -m", "curl --noproxy '*' -fsS", "binary?os=$os&arch=$arch", `"$bin" install`}},
		{"install.ps1", []string{"Invoke-WebRequest", "binary?os=windows&arch=$Arch", "& $Bin install"}},
	} {
		req := httptest.NewRequest("GET", "http://localhost:18080"+localBridgePrefix+tc.name, nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 200 || w.Header().Get("Content-Disposition") != "attachment; filename="+tc.name {
			t.Fatalf("%s response: %d %v", tc.name, w.Code, w.Header())
		}
		for _, substr := range append(tc.contains, "https://localhost:18080"+localBridgePrefix, bridgeidentity.ExtensionID) {
			if !strings.Contains(w.Body.String(), substr) {
				t.Errorf("%s missing %q", tc.name, substr)
			}
		}
	}
	req := httptest.NewRequest("GET", localBridgePrefix+"install.sh", nil)
	req.Host = "local'bad"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("unsafe host returned %d", w.Code)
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
