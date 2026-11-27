package netproxy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type Func func(*http.Request) (*url.URL, error)

func ParseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("地址须为有效的 http:// 或 https:// URL")
	}
	return u, nil
}

func Mask(u *url.URL) string {
	if u.User != nil {
		return u.Redacted()
	}
	return u.String()
}

func Bypass(host, noProxy string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ip := net.ParseIP(host)
	if host == "localhost" || ip.IsLoopback() {
		return true
	}
	for _, entry := range strings.Split(noProxy, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		switch {
		case entry == "":
			continue
		case entry == "*", entry == host:
			return true
		case strings.HasPrefix(entry, "."):
			if strings.HasSuffix(host, entry) {
				return true
			}
		case ip != nil:
			if _, subnet, err := net.ParseCIDR(entry); err == nil && subnet.Contains(ip) {
				return true
			}
		}
	}
	return false
}

// Scrub removes the proxy password in the forms used in URLs and HTTP Basic auth.
func Scrub(message string, proxy *url.URL) string {
	if proxy == nil || proxy.User == nil {
		return message
	}
	password, ok := proxy.User.Password()
	if !ok || password == "" {
		return message
	}
	encoded := url.UserPassword("", password).String()[1:]
	auth := base64.StdEncoding.EncodeToString([]byte(proxy.User.Username() + ":" + password))
	jsonPassword, _ := json.Marshal(password)
	escaped := string(jsonPassword[1 : len(jsonPassword)-1])
	return strings.NewReplacer(proxy.User.String(), proxy.User.Username()+":****",
		auth, "****", encoded, "****", escaped, "****", password, "****").Replace(message)
}

type redactionKey struct{}

type redaction struct {
	mu      sync.Mutex
	proxies []*url.URL
}

// Track attaches a request-local redactor that uses the proxies selected by the
// transport, including any redirects or configuration changes during the request.
func Track(req *http.Request) (*http.Request, func(string) string) {
	state := &redaction{}
	return req.WithContext(context.WithValue(req.Context(), redactionKey{}, state)), func(msg string) string {
		state.mu.Lock()
		defer state.mu.Unlock()
		for _, proxy := range state.proxies {
			msg = Scrub(msg, proxy)
		}
		return msg
	}
}

func (fn Func) Track(req *http.Request) (*url.URL, error) {
	proxy, err := fn(req)
	if proxy != nil && proxy.User != nil {
		if state, ok := req.Context().Value(redactionKey{}).(*redaction); ok {
			state.mu.Lock()
			state.proxies = append(state.proxies, proxy)
			state.mu.Unlock()
		}
	}
	return proxy, err
}

// ConnectError records a proxy's status without exposing its status text.
type ConnectError struct{ Status int }

func (e ConnectError) Error() string {
	return fmt.Sprintf("代理 CONNECT 返回 HTTP %d", e.Status)
}

func CheckConnectResponse(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
	if resp.StatusCode != http.StatusOK {
		return ConnectError{Status: resp.StatusCode}
	}
	return nil
}

var standardTransport = http.DefaultTransport.(*http.Transport)

func NewTransport() *http.Transport {
	tr := standardTransport.Clone()
	tr.OnProxyConnectResponse = CheckConnectResponse
	return tr
}

// DefaultOverride preserves the HTTP client's support for an explicitly supplied
// default RoundTripper, such as an in-process transport without a network dialer.
type DefaultOverride struct{ Transport *http.Transport }

func (t DefaultOverride) RoundTrip(req *http.Request) (*http.Response, error) {
	if fallback := http.DefaultTransport; fallback != standardTransport {
		return fallback.RoundTrip(req)
	}
	return t.Transport.RoundTrip(req)
}
