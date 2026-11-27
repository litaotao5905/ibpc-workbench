package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"

	"ibpc-workbench/extensions"
	"ibpc-workbench/internal/bridgeidentity"
)

const localBridgePrefix = "/api/workspace/local-bridge/"
const extensionDir = "ibpc-workspace-bridge"

var bridgeHost = regexp.MustCompile(`^(?:[a-zA-Z0-9.-]+|\[[a-fA-F0-9:.]+\])(?::[0-9]{1,5})?$`)

// RegisterLocalBridgeRoutes serves public installers so terminal downloads do not need browser cookies.
func RegisterLocalBridgeRoutes(mux *http.ServeMux, binaries fs.FS) {
	registerLocalBridgeRoutes(mux, binaries, os.DirFS("bridge-bin"))
}

func registerLocalBridgeRoutes(mux *http.ServeMux, embedded, disk fs.FS) {
	mux.HandleFunc("GET "+localBridgePrefix+"extension.zip", func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		z := zip.NewWriter(&body)
		ext, err := fs.Sub(extensions.FS, extensionDir)
		if err == nil {
			err = z.AddFS(ext)
		}
		if closeErr := z.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			http.Error(w, "could not package extension", http.StatusInternalServerError)
			return
		}
		bridgeDownload(w, extensionDir+".zip", "application/zip", body.Bytes())
	})
	for _, script := range []struct{ name, body string }{{"install.sh", bridgeShell}, {"install.ps1", bridgePowerShell}} {
		mux.HandleFunc("GET "+localBridgePrefix+script.name, func(w http.ResponseWriter, r *http.Request) {
			if !bridgeHost.MatchString(r.Host) {
				http.Error(w, "invalid request host", http.StatusBadRequest)
				return
			}
			scheme := "http"
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
				scheme = "https"
			}
			base := scheme + "://" + r.Host + localBridgePrefix
			bridgeDownload(w, script.name, "text/plain; charset=utf-8", []byte(fmt.Sprintf(script.body, base, bridgeidentity.ExtensionID)))
		})
	}
	mux.HandleFunc("GET "+localBridgePrefix+"binary", func(w http.ResponseWriter, r *http.Request) {
		platform, arch := r.URL.Query().Get("os"), r.URL.Query().Get("arch")
		if (platform != "darwin" && platform != "linux" && platform != "windows") || (arch != "amd64" && arch != "arm64") {
			bridgeJSONError(w, http.StatusBadRequest, "INVALID_PLATFORM", "请指定 os=darwin|linux|windows 和 arch=amd64|arm64")
			return
		}
		name := "ibpc-local-bridge-" + platform + "-" + arch
		if platform == "windows" {
			name += ".exe"
		}
		for _, source := range []fs.FS{embedded, disk} {
			if source != nil {
				if data, err := fs.ReadFile(source, name); err == nil {
					bridgeDownload(w, path.Base(name), "application/octet-stream", data)
					return
				}
			}
		}
		bridgeJSONError(w, http.StatusNotFound, "BINARY_NOT_PACKAGED", "该平台的小程序尚未打包。请在服务端执行 scripts/build-local-bridge.sh，或使用 -tags embed_bridge 重新构建工作台。")
	})
}

func bridgeDownload(w http.ResponseWriter, name, mime string, data []byte) {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func bridgeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": code, "message": message})
}

const bridgeShell = `#!/usr/bin/env bash
set -euo pipefail
base='%s'
ext_id='%s'
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo 'Use install.ps1 on Windows' >&2; exit 1 ;;
esac
case "$(uname -m)" in
  arm64|aarch64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo 'Unsupported CPU architecture' >&2; exit 1 ;;
esac
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
bin="$tmp/ibpc-local-bridge"
if ! curl --noproxy '*' -fsS -o "$bin" -- "${base}binary?os=$os&arch=$arch"; then
  echo 'Bridge download failed. Check that the workbench has built this platform with scripts/build-local-bridge.sh.' >&2
  exit 1
fi
chmod 700 "$bin"
"$bin" install --ext-id "$ext_id"
`

const bridgePowerShell = `$ErrorActionPreference = 'Stop'
$Base = '%s'
$ExtensionId = '%s'
$Cpu = $env:PROCESSOR_ARCHITEW6432
if (!$Cpu) { $Cpu = $env:PROCESSOR_ARCHITECTURE }
$Arch = switch ($Cpu) {
  'ARM64' { 'arm64' }
  'AMD64' { 'amd64' }
  default { throw 'Unsupported CPU architecture' }
}
$Temp = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $Temp | Out-Null
$Bin = Join-Path $Temp 'ibpc-local-bridge.exe'
try {
  Invoke-WebRequest -UseBasicParsing -Uri "${Base}binary?os=windows&arch=$Arch" -OutFile $Bin
  & $Bin install --ext-id $ExtensionId
  if ($LASTEXITCODE -ne 0) { throw "Bridge install failed ($LASTEXITCODE)" }
} finally {
  Remove-Item -LiteralPath $Temp -Recurse -Force
}
`
