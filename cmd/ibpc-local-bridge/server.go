package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

var validServerPattern = regexp.MustCompile(`^https?://[a-zA-Z0-9.-]+(?::[0-9]{1,5})?$`)
var validIDPattern = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
var validTokenPattern = regexp.MustCompile(`^[0-9a-f]{32,128}$`)

type tunnelTarget struct {
	ServerURL string `json:"server_url"`
	BridgeID  string `json:"bridge_id"`
	Token     string `json:"token"`
}

type daemonConfig struct {
	Tunnels []tunnelTarget `json:"tunnels"`
	Tokens  []string       `json:"tokens,omitempty"` // Legacy daemon shutdown during upgrade.
}

func (target tunnelTarget) validate() error {
	if _, ok := normalizeServer(target.ServerURL); !ok {
		return errors.New("invalid --server")
	}
	if !validIDPattern.MatchString(target.BridgeID) {
		return errors.New("invalid --bridge-id")
	}
	if !validTokenPattern.MatchString(target.Token) {
		return errors.New("invalid --token")
	}
	return nil
}

func (b bridge) daemonPath() string {
	return filepath.Join(filepath.Dir(b.config), "daemon.json")
}

func normalizeServer(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !validServerPattern.MatchString(raw) {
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
	return u.Scheme + "://" + strings.ToLower(u.Host), true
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

func (b bridge) daemonStatePath(name string) string {
	return filepath.Join(filepath.Dir(b.config), "daemon."+name)
}

func (b bridge) daemonLock() (*os.File, bool, error) {
	if err := os.MkdirAll(filepath.Dir(b.config), 0700); err != nil {
		return nil, false, err
	}
	file, err := os.OpenFile(b.daemonStatePath("run"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	locked, err := tryLockDaemon(file)
	if err != nil || !locked {
		_ = file.Close()
		return nil, false, err
	}
	return file, true, nil
}

func (b bridge) runningPID() int {
	file, locked, err := b.daemonLock()
	if err != nil {
		return 0
	}
	if locked {
		_ = file.Close()
		return 0
	}
	data, _ := os.ReadFile(b.daemonStatePath("pid"))
	pid, _ := strconv.Atoi(string(data))
	return pid
}

func (b bridge) waitDaemon(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b.runningPID() > 0 {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("daemon startup timed out")
}

func (b bridge) stopDaemon() error {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		file, locked, err := b.daemonLock()
		if err != nil {
			return err
		}
		if locked {
			return file.Close()
		}
		pid, err := os.ReadFile(b.daemonStatePath("pid"))
		if err == nil {
			err = writeInstallFile(b.daemonStatePath("stop"), 0600, func(w io.Writer) error {
				_, err := w.Write(pid)
				return err
			})
			if err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("daemon shutdown timed out")
}

func (b bridge) serve() error {
	cfg, err := b.loadDaemon()
	if err != nil {
		return err
	}
	if len(cfg.Tunnels) == 0 {
		return errors.New("no configured workbench tunnels")
	}
	for _, target := range cfg.Tunnels {
		if err := target.validate(); err != nil {
			return err
		}
	}
	lock, locked, err := b.daemonLock()
	if err != nil {
		return err
	}
	if !locked {
		return nil
	}
	defer lock.Close()
	pid := strconv.Itoa(os.Getpid())
	if err := writeInstallFile(b.daemonStatePath("pid"), 0600, func(w io.Writer) error {
		_, err := io.WriteString(w, pid)
		return err
	}); err != nil {
		return err
	}
	defer os.Remove(b.daemonStatePath("pid"))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var workers sync.WaitGroup
	for _, target := range cfg.Tunnels {
		workers.Add(1)
		go func(target tunnelTarget) {
			defer workers.Done()
			b.runTarget(ctx, target)
		}(target)
	}
	poll := time.NewTicker(150 * time.Millisecond)
	defer poll.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-poll.C:
			data, err := os.ReadFile(b.daemonStatePath("stop"))
			if err == nil && string(data) == pid {
				cancel()
			}
		}
	}
	workers.Wait()
	_ = os.Remove(b.daemonStatePath("stop"))
	return nil
}

func (b bridge) runTarget(ctx context.Context, target tunnelTarget) {
	delay := time.Second
	for ctx.Err() == nil {
		if b.connectTarget(ctx, target) {
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			delay = min(delay*2, 30*time.Second)
		}
	}
}

func bridgeSocketURL(server string) string {
	if host, ok := strings.CutPrefix(server, "https://"); ok {
		return "wss://" + host + "/api/workspace/local-bridge/tunnel"
	}
	return "ws://" + strings.TrimPrefix(server, "http://") + "/api/workspace/local-bridge/tunnel"
}

func (b bridge) connectTarget(ctx context.Context, target tunnelTarget) bool {
	name, _ := os.Hostname()
	header := http.Header{
		"X-IBPC-Bridge-ID":   {target.BridgeID},
		"Authorization":      {"Bearer " + target.Token},
		"X-IBPC-Bridge-OS":   {runtime.GOOS},
		"X-IBPC-Bridge-Arch": {runtime.GOARCH},
		"X-IBPC-Bridge-Name": {name},
	}
	socketURL := bridgeSocketURL(target.ServerURL)
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second
	conn, resp, err := dialer.DialContext(ctx, socketURL, header)
	if err != nil && ctx.Err() == nil && dialer.Proxy != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		dialer.Proxy = nil
		conn, resp, err = dialer.DialContext(ctx, socketURL, header)
	}
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return false
	}
	connectedAt := time.Now()
	defer conn.Close()
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(session, func() { _ = conn.Close() })
	defer stop()
	conn.SetReadLimit(1 << 20)
	const pingWait = 65 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(pingWait))
	pong := conn.PingHandler()
	conn.SetPingHandler(func(payload string) error {
		_ = conn.SetReadDeadline(time.Now().Add(pingWait))
		return pong(payload)
	})

	var writeMu sync.Mutex
	requests := make(chan struct{}, 32)
	picker := make(chan struct{}, 1)
	send := func(id string, result response) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := conn.WriteJSON(struct {
			ID     string   `json:"req_id"`
			Result response `json:"result"`
		}{id, result}); err != nil {
			_ = conn.Close()
		}
	}
	var workers sync.WaitGroup
	for {
		var call struct {
			ID string `json:"req_id"`
			request
		}
		if err := conn.ReadJSON(&call); err != nil {
			break
		}
		if call.ID == "" {
			continue
		}
		select {
		case requests <- struct{}{}:
			workers.Add(1)
			go func(id string, req request) {
				defer workers.Done()
				defer func() { <-requests }()
				if req.Op == "pick_root" {
					select {
					case picker <- struct{}{}:
						defer func() { <-picker }()
					default:
						send(id, failure("PICK_IN_PROGRESS", "请先完成本机目录选择"))
						return
					}
				}
				timeout := 30 * time.Second
				if req.Op == "pick_root" {
					timeout = 5 * time.Minute
				}
				callCtx, done := context.WithTimeout(session, timeout)
				defer done()
				send(id, b.handleContext(callCtx, req))
			}(call.ID, call.request)
		default:
			send(call.ID, failure("BRIDGE_BUSY", "本机小程序繁忙，请重试"))
		}
	}
	cancel()
	// Closing here also interrupts writers before waiting for local operations.
	_ = conn.Close()
	workers.Wait()
	return time.Since(connectedAt) >= 30*time.Second
}

func legacyShutdown(tokens []string) error {
	if len(tokens) == 0 {
		return nil
	}
	// Only used to migrate installations that still run the old loopback daemon.
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:18099/shutdown", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-IBPC-Bridge-Token", tokens[len(tokens)-1])
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil
		}
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("legacy daemon shutdown: HTTP %d", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:18099/health")
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil
		}
		if err == nil {
			_ = resp.Body.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("legacy daemon shutdown timed out")
}
