package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/internal/netproxy"
	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
	"ibpc-workbench/storage"
)

const defaultNoProxy = "127.0.0.1,localhost,192.168.0.0/16,10.0.0.0/8,172.16.0.0/12,.feishu.cn,.larkoffice.com"
const defaultProxyTestTarget = "https://generativelanguage.googleapis.com"

type ProxyConfigInput struct {
	Enabled  bool   `json:"enabled"`
	Scope    string `json:"scope"`
	ProxyURL string `json:"proxy_url"`
	NoProxy  string `json:"no_proxy"`
}

type ProxyConfigView struct {
	ProxyConfigInput
	HasAuth       bool      `json:"has_auth"`
	EffectiveMode string    `json:"effective_mode"`
	EnvProxyHint  string    `json:"env_proxy_hint,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
	UpdatedBy     string    `json:"updated_by,omitempty"`
}

type ProxyTestResult struct {
	OK         bool   `json:"ok"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Error      string `json:"error,omitempty"`
}

func configuredProxy(store *storage.Store) model.ProxyConfig {
	if store != nil {
		if cfg := store.GetProxyConfig(); cfg != nil {
			return *cfg
		}
	}
	return model.ProxyConfig{Scope: "ai", NoProxy: defaultNoProxy}
}

func proxyEnvHint() string {
	var hints []string
	for _, scheme := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
		raw := os.Getenv(scheme)
		if raw == "" {
			raw = os.Getenv(strings.ToLower(scheme))
		}
		if raw == "" {
			continue
		}
		hint := "已设置"
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			hint = u.Scheme + "://" + u.Host
			if u.User != nil {
				hint += "（含凭据）"
			}
		}
		hints = append(hints, scheme+"="+hint)
	}
	return strings.Join(hints, " · ")
}

func (s *WorkbenchService) GetProxyConfigView() ProxyConfigView {
	cfg := configuredProxy(s.accountStore)
	view := ProxyConfigView{
		ProxyConfigInput: ProxyConfigInput{Enabled: cfg.Enabled, Scope: cfg.Scope, NoProxy: cfg.NoProxy},
		UpdatedAt:        cfg.UpdatedAt, UpdatedBy: cfg.UpdatedBy,
		EffectiveMode: "direct", EnvProxyHint: proxyEnvHint(),
	}
	if u, err := netproxy.ParseHTTPURL(cfg.ProxyURL); err == nil {
		view.ProxyURL, view.HasAuth = netproxy.Mask(u), u.User != nil
	}
	if cfg.Enabled {
		view.EffectiveMode = "custom"
	} else if view.EnvProxyHint != "" {
		view.EffectiveMode = "env"
	}
	return view
}

func (s *WorkbenchService) mergeProxyInput(in ProxyConfigInput) (model.ProxyConfig, error) {
	cfg := model.ProxyConfig{Enabled: in.Enabled, Scope: strings.TrimSpace(in.Scope),
		ProxyURL: strings.TrimSpace(in.ProxyURL), NoProxy: strings.TrimSpace(in.NoProxy)}
	if cfg.Scope == "" {
		cfg.Scope = "ai"
	}
	if cfg.Scope != "ai" && cfg.Scope != "global" {
		return cfg, errors.New("代理作用域须为 ai 或 global")
	}
	previous := configuredProxy(s.accountStore).ProxyURL
	if cfg.ProxyURL == config.MaskedValue {
		cfg.ProxyURL = previous
	}
	if cfg.ProxyURL == "" && !cfg.Enabled {
		return cfg, nil
	}
	u, err := netproxy.ParseHTTPURL(cfg.ProxyURL)
	if err != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return cfg, errors.New("代理地址须为 http:// 或 https://，且只包含主机、端口和可选凭据")
	}
	if old, err := netproxy.ParseHTTPURL(previous); err == nil && cfg.ProxyURL == netproxy.Mask(old) {
		u = old
	}
	cfg.ProxyURL = u.String()
	return cfg, nil
}

func (s *WorkbenchService) SaveProxyConfig(actor Actor, in ProxyConfigInput) (ProxyConfigView, error) {
	root := s
	if s.rootService != nil {
		root = s.rootService
	}
	root.proxyMu.Lock()
	defer root.proxyMu.Unlock()

	cfg, err := s.mergeProxyInput(in)
	if err != nil {
		return ProxyConfigView{}, err
	}
	cfg.UpdatedBy = actor.Name
	if cfg.UpdatedBy == "" {
		cfg.UpdatedBy = actor.OpenID
	}
	if _, err := s.accountStore.SaveProxyConfig(cfg); err != nil {
		return ProxyConfigView{}, err
	}
	if root.piAgent != nil {
		configurePiProxy(root.piAgent, cfg)
	}
	return s.GetProxyConfigView(), nil
}

func configurePiProxy(runner *piagent.Runner, cfg model.ProxyConfig) {
	runner.SetProxy(cfg.Enabled, cfg.ProxyURL, cfg.NoProxy)
	runner.Reset()
}

func selectProxy(cfg model.ProxyConfig, ai bool, req *http.Request) (*url.URL, error) {
	if !cfg.Enabled {
		return http.ProxyFromEnvironment(req)
	}
	if (!ai && cfg.Scope != "global") || netproxy.Bypass(req.URL.Hostname(), cfg.NoProxy) {
		return nil, nil
	}
	return netproxy.ParseHTTPURL(cfg.ProxyURL)
}

func dynamicProxy(store *storage.Store, ai bool) netproxy.Func {
	return func(req *http.Request) (*url.URL, error) {
		return selectProxy(configuredProxy(store), ai, req)
	}
}

type probeProxyKey struct{}

func (s *WorkbenchService) proxyClients() (ai, probe *http.Client) {
	if s.rootService != nil {
		return s.rootService.proxyClients()
	}
	s.aiHTTPOnce.Do(func() {
		tr := netproxy.NewTransport()
		tr.Proxy = dynamicProxy(s.accountStore, true).Track
		s.aiHTTP = &http.Client{Transport: tr}

		probeTransport := tr.Clone()
		probeTransport.DisableKeepAlives = true
		probeTransport.Proxy = func(req *http.Request) (*url.URL, error) {
			// Each probe carries its own routing decision, including unsaved configurations.
			proxy, _ := req.Context().Value(probeProxyKey{}).(*url.URL)
			return proxy, nil
		}
		s.proxyTestHTTP = &http.Client{
			Transport: probeTransport, Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	})
	return s.aiHTTP, s.proxyTestHTTP
}

func (s *WorkbenchService) TestProxyConfig(ctx context.Context, in *ProxyConfigInput, target string) ProxyTestResult {
	cfg := configuredProxy(s.accountStore)
	if in != nil {
		var err error
		cfg, err = s.mergeProxyInput(*in)
		if err != nil {
			return ProxyTestResult{Error: err.Error()}
		}
	}
	target = strings.TrimSpace(target)
	if target == "" {
		target = defaultProxyTestTarget
	}
	u, err := netproxy.ParseHTTPURL(target)
	if err != nil || u.User != nil {
		return ProxyTestResult{Error: "测试目标须为有效的 http:// 或 https:// URL，且不能包含凭据"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ProxyTestResult{Error: "测试目标地址无效"}
	}
	proxy, err := selectProxy(cfg, true, req)
	if err != nil {
		return ProxyTestResult{Error: "代理地址无效"}
	}
	_, client := s.proxyClients()
	req = req.WithContext(context.WithValue(req.Context(), probeProxyKey{}, proxy))
	start := time.Now()
	resp, err := client.Do(req)
	result := ProxyTestResult{ElapsedMS: time.Since(start).Milliseconds()}
	if err != nil {
		var connectErr netproxy.ConnectError
		if errors.As(err, &connectErr) {
			result.HTTPStatus, result.Error = connectErr.Status, connectErr.Error()
		} else {
			result.Error = "连接失败，请检查代理、目标地址及 TLS 配置"
		}
		return result
	}
	defer resp.Body.Close()
	result.HTTPStatus = resp.StatusCode
	if proxy != nil && (resp.StatusCode == 407 || (u.Scheme == "http" && (resp.StatusCode == 502 || resp.StatusCode == 503))) {
		result.Error = fmt.Sprintf("代理返回 HTTP %d", resp.StatusCode)
		return result
	}
	result.OK = true
	return result
}
