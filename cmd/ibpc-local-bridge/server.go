package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var validOriginPattern = regexp.MustCompile(`^https?://[a-zA-Z0-9.-]+(?::[0-9]{1,5})?$`)
var validTokenPattern = regexp.MustCompile(`^[0-9a-f]{32,128}$`)

const defaultAddr = "127.0.0.1:18099"
const maxTokens = 32
const tokenHeader = "X-IBPC-Bridge-Token"

type daemonConfig struct {
	Origins []string `json:"origins,omitempty"`
	Tokens  []string `json:"tokens,omitempty"`
}

type httpBridge struct {
	bridge
	addr     string
	mu       sync.Mutex
	server   *http.Server
	shutdown chan struct{}
	pairing  sync.Mutex
	isPair   bool
}

var confirmPairPrompt = defaultConfirmPairPrompt

func (b bridge) daemonPath() string {
	return filepath.Join(filepath.Dir(b.config), "daemon.json")
}

func normalizeOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !validOriginPattern.MatchString(raw) {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	if u.Host == "" {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}

func builtinOriginAllowed(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	switch host {
	case "localhost", "127.0.0.1":
		return true
	case "224g1j6892.zicp.fun", "192.168.3.171":
		return port == "18080" || port == "18081"
	default:
		return false
	}
}

func (b bridge) loadDaemon() (daemonConfig, error) {
	var cfg daemonConfig
	data, err := os.ReadFile(b.daemonPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (b bridge) updateDaemon(change func(*daemonConfig) error) error {
	dir := filepath.Dir(b.daemonPath())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockRoots(lock); err != nil {
		return err
	}
	cfg, err := b.loadDaemon()
	if err != nil {
		return err
	}
	if err := change(&cfg); err != nil {
		return err
	}
	return writeInstallFile(b.daemonPath(), 0600, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		return enc.Encode(cfg)
	})
}

func (cfg daemonConfig) hasToken(provided string) bool {
	if provided == "" {
		return false
	}
	ok := false
	for _, token := range cfg.Tokens {
		if len(token) != len(provided) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(provided)) == 1 {
			ok = true
		}
	}
	return ok
}

func (b bridge) originAllowed(origin string) bool {
	normalized, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	if builtinOriginAllowed(normalized) {
		return true
	}
	cfg, err := b.loadDaemon()
	if err != nil {
		return false
	}
	for _, item := range cfg.Origins {
		if stored, ok := normalizeOrigin(item); ok && stored == normalized {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *httpBridge) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	w.Header().Set("Vary", "Origin")
	allowed := origin != "" && h.originAllowed(origin)
	if allowed {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-IBPC-Bridge-Token")
		w.Header().Set("Access-Control-Allow-Private-Network", "true")
	}
	if r.Method == http.MethodOptions {
		if origin != "" && !allowed {
			http.Error(w, "forbidden", http.StatusForbidden)
			return false
		}
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

func (h *httpBridge) requireOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || !h.originAllowed(origin) {
		writeJSON(w, http.StatusForbidden, response{"ok": false, "code": "FORBIDDEN_ORIGIN", "message": "来源未授权"})
		return false
	}
	return true
}

func (h *httpBridge) requireToken(w http.ResponseWriter, r *http.Request) bool {
	cfg, err := h.loadDaemon()
	if err != nil || !cfg.hasToken(r.Header.Get(tokenHeader)) {
		writeJSON(w, http.StatusUnauthorized, response{
			"ok": false, "code": "UNAUTHORIZED",
			"message": "本机小程序未授权当前浏览器，请点击一键授权",
		})
		return false
	}
	return true
}

func (h *httpBridge) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !h.applyCORS(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, response{
		"ok": true, "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH,
	})
}

func (h *httpBridge) handlePair(w http.ResponseWriter, r *http.Request) {
	if !h.applyCORS(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.requireOrigin(w, r) {
		return
	}
	h.pairing.Lock()
	if h.isPair {
		h.pairing.Unlock()
		writeJSON(w, http.StatusConflict, response{"ok": false, "code": "PAIR_IN_PROGRESS", "message": "请先完成本机授权弹窗确认"})
		return
	}
	h.isPair = true
	h.pairing.Unlock()
	defer func() {
		h.pairing.Lock()
		h.isPair = false
		h.pairing.Unlock()
	}()
	origin := r.Header.Get("Origin")
	if !confirmPairPrompt(origin) {
		writeJSON(w, http.StatusForbidden, response{
			"ok": false, "code": "PAIR_DENIED", "message": "已取消浏览器授权",
		})
		return
	}
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		writeJSON(w, http.StatusInternalServerError, response{"ok": false, "code": "BRIDGE_ERROR", "message": "无法生成授权令牌"})
		return
	}
	token := hex.EncodeToString(tokenBytes[:])
	if err := h.updateDaemon(func(cfg *daemonConfig) error {
		cfg.Tokens = appendToken(cfg.Tokens, token)
		return nil
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, response{"ok": false, "code": "BRIDGE_ERROR", "message": "无法保存授权令牌"})
		return
	}
	writeJSON(w, http.StatusOK, response{"ok": true, "token": token})
}

func appendToken(tokens []string, token string) []string {
	next := make([]string, 0, len(tokens)+1)
	for _, item := range tokens {
		if item != token {
			next = append(next, item)
		}
	}
	next = append(next, token)
	if len(next) > maxTokens {
		next = next[len(next)-maxTokens:]
	}
	return next
}

func (h *httpBridge) handleRPC(w http.ResponseWriter, r *http.Request) {
	if !h.applyCORS(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.requireOrigin(w, r) {
		return
	}
	if !h.requireToken(w, r) {
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMessage+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, response{"ok": false, "code": "BAD_REQUEST", "message": "无法读取请求"})
		return
	}
	if len(body) > maxMessage {
		writeJSON(w, http.StatusRequestEntityTooLarge, response{"ok": false, "code": "REQUEST_TOO_LARGE", "message": "请求过大"})
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, response{"ok": false, "code": "BAD_REQUEST", "message": "无效的 JSON 请求"})
		return
	}
	writeJSON(w, http.StatusOK, h.handle(req))
}

func (h *httpBridge) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if !h.applyCORS(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != "" {
		writeJSON(w, http.StatusForbidden, response{"ok": false, "code": "FORBIDDEN_ORIGIN", "message": "禁止浏览器调用关闭接口"})
		return
	}
	if !h.requireToken(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, response{"ok": true})
	go func() {
		time.Sleep(50 * time.Millisecond)
		h.mu.Lock()
		srv := h.server
		h.mu.Unlock()
		if srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		}
		select {
		case <-h.shutdown:
		default:
			close(h.shutdown)
		}
	}()
}

func (b bridge) serve(addr string) error {
	if addr == "" {
		addr = defaultAddr
	}
	h := &httpBridge{bridge: b, addr: addr, shutdown: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/pair", h.handlePair)
	mux.HandleFunc("/rpc", h.handleRPC)
	mux.HandleFunc("/shutdown", h.handleShutdown)
	srv := &http.Server{Addr: addr, Handler: mux}
	h.mu.Lock()
	h.server = srv
	h.mu.Unlock()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-h.shutdown:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		err := <-errCh
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func defaultConfirmPairPrompt(origin string) bool {
	title := "iBPC 本地工作区"
	message := "是否授权浏览器访问本机工作区？\n" + origin
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("osascript", "-e", `on run argv
set theTitle to item 1 of argv
set theMessage to item 2 of argv
try
  display dialog theMessage with title theTitle buttons {"拒绝", "允许"} default button "允许" cancel button "拒绝" with icon caution
  return "ok"
on error
  return "cancel"
end try
end run`, title, message)
		out, err := cmd.Output()
		return err == nil && strings.TrimSpace(string(out)) == "ok"
	case "windows":
		cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-Command", `
Add-Type -AssemblyName System.Windows.Forms
$result = [System.Windows.Forms.MessageBox]::Show(
  $env:IBPC_PAIR_MESSAGE,
  $env:IBPC_PAIR_TITLE,
  [System.Windows.Forms.MessageBoxButtons]::YesNo,
  [System.Windows.Forms.MessageBoxIcon]::Question
)
if ($result -eq [System.Windows.Forms.DialogResult]::Yes) { exit 0 } else { exit 1 }
`)
		cmd.Env = append(os.Environ(), "IBPC_PAIR_TITLE="+title, "IBPC_PAIR_MESSAGE="+message)
		return cmd.Run() == nil
	case "linux":
		if path, err := exec.LookPath("zenity"); err == nil {
			cmd := exec.Command(path, "--question", "--title="+title, "--text="+message)
			return cmd.Run() == nil
		}
		if path, err := exec.LookPath("kdialog"); err == nil {
			cmd := exec.Command(path, "--yesno", message, "--title", title)
			return cmd.Run() == nil
		}
		return false
	default:
		return false
	}
}

func waitHealth(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := "http://" + addr + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("daemon health check timed out at %s", addr)
}

func requestShutdown(addr string, token string) error {
	if token == "" {
		return errors.New("missing token")
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/shutdown", nil)
	if err != nil {
		return err
	}
	req.Header.Set(tokenHeader, token)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("shutdown status %d", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			return nil
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("daemon did not exit after shutdown")
}

func waitPortFree(addr string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
}
