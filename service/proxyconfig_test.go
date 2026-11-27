package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func newProxyTestService(t *testing.T) *WorkbenchService {
	t.Helper()
	store, err := storage.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &WorkbenchService{accountStore: store}
}

func TestProxyConfigRoutingAndCredentials(t *testing.T) {
	s := newProxyTestService(t)
	t.Setenv("HTTPS_PROXY", "http://envuser:env-secret@proxy.example")
	if v := s.GetProxyConfigView(); v.Scope != "ai" || v.NoProxy != defaultNoProxy || v.EffectiveMode != "env" || strings.Contains(v.EnvProxyHint, "env-secret") {
		t.Fatalf("unexpected defaults: %+v", v)
	}
	in := ProxyConfigInput{Enabled: true, ProxyURL: "http://user:secret%40word@proxy.example:8080", NoProxy: "exact.example,.feishu.cn,10.0.0.0/8,fd00::/8"}
	v, err := s.SaveProxyConfig(Actor{OpenID: "admin"}, in)
	if err != nil || !v.HasAuth || v.EffectiveMode != "custom" || v.UpdatedBy != "admin" || strings.Contains(v.ProxyURL, "secret") {
		t.Fatalf("unexpected saved view: %+v, %v", v, err)
	}
	ai := dynamicProxy(s.accountStore, true)
	feishu := dynamicProxy(s.accountStore, false)
	external := httptest.NewRequest(http.MethodGet, "https://other.example/", nil)
	if p, err := ai(external); err != nil || p == nil {
		t.Fatalf("AI proxy missing: %v, %v", p, err)
	}
	if p, _ := feishu(external); p != nil {
		t.Fatal("AI scope affected Feishu")
	}
	in.Scope, in.ProxyURL = "global", v.ProxyURL
	if _, err := s.SaveProxyConfig(Actor{}, in); err != nil {
		t.Fatal(err)
	}
	p, err := feishu(external)
	if err != nil || p == nil {
		t.Fatalf("global Feishu proxy missing: %v, %v", p, err)
	}
	if password, _ := p.User.Password(); password != "secret@word" {
		t.Fatal("masked round trip changed password")
	}
	for target, bypass := range map[string]bool{
		"https://EXACT.example": true, "https://sub.exact.example": false,
		"https://open.feishu.cn": true, "https://notfeishu.cn": false,
		"http://10.3.4.5": true, "http://11.3.4.5": false,
		"http://[fd00::1]": true, "http://127.0.0.1": true, "http://localhost": true,
	} {
		req := &http.Request{URL: mustProxyTestURL(t, target)}
		p, err := feishu(req)
		if err != nil || (p == nil) != bypass {
			t.Errorf("routing for %s: bypass=%v err=%v", target, p == nil, err)
		}
	}
	in.ProxyURL = "http://proxy.example:8080"
	v, err = s.SaveProxyConfig(Actor{}, in)
	if err != nil || v.HasAuth {
		t.Fatalf("credential clearing failed: %+v, %v", v, err)
	}
	in.Enabled, in.ProxyURL = false, ""
	if _, err := s.SaveProxyConfig(Actor{}, in); err != nil {
		t.Fatal(err)
	}
	expected, _ := http.ProxyFromEnvironment(external)
	actual, _ := feishu(external)
	if fmt.Sprint(expected) != fmt.Sprint(actual) {
		t.Fatal("disabled config did not restore environment routing")
	}
}

func mustProxyTestURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestProxyConfigProbeAndAIHotReload(t *testing.T) {
	s := newProxyTestService(t)
	makeProxy := func(reply string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodConnect {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if r.URL.Hostname() != "model.invalid" || !r.URL.IsAbs() {
				t.Errorf("unexpected proxy request: %s", r.URL)
			}
			switch r.URL.Path {
			case "/chat/completions":
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, reply)
			case "/auth":
				w.WriteHeader(http.StatusProxyAuthRequired)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
	}
	first, second := makeProxy("first"), makeProxy("second")
	defer first.Close()
	defer second.Close()
	ctx := context.Background()
	in := ProxyConfigInput{Enabled: true, ProxyURL: first.URL}
	for _, tc := range []struct {
		target string
		status int
		ok     bool
	}{
		{"http://model.invalid/", 404, true},
		{"http://model.invalid/auth", 407, false},
		{"https://model.invalid/", 502, false},
		{"file:///tmp/test", 0, false},
	} {
		r := s.TestProxyConfig(ctx, &in, tc.target)
		if r.OK != tc.ok || r.HTTPStatus != tc.status {
			t.Errorf("probe %s: %+v", tc.target, r)
		}
	}
	if s.accountStore.GetProxyConfig() != nil {
		t.Fatal("probe persisted transient configuration")
	}
	if _, err := s.accountStore.SaveAIConfig(model.AIConfig{BaseURL: "http://model.invalid", APIKey: "unit-key", Model: "test-model"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ proxy, reply string }{{first.URL, "first"}, {second.URL, "second"}} {
		in.ProxyURL = tc.proxy
		if _, err := s.SaveProxyConfig(Actor{}, in); err != nil {
			t.Fatal(err)
		}
		reply, err := s.AIChat(ctx, nil, AIChatOptions{})
		if err != nil || reply != tc.reply {
			t.Fatalf("AI used wrong proxy: %q %v", reply, err)
		}
	}
}

func TestProxyConfigProbeCompletesTLS(t *testing.T) {
	s := newProxyTestService(t)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer target.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "example.com:443" {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstream, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		deadline := time.Now().Add(5 * time.Second)
		_ = conn.SetDeadline(deadline)
		_ = upstream.SetDeadline(deadline)
		fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
		if err := rw.Flush(); err != nil {
			t.Error(err)
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(upstream, rw)
		}()
		_, _ = io.Copy(conn, upstream)
		_ = conn.Close()
		<-done
	}))
	defer proxy.Close()

	_, client := s.proxyClients()
	roots := x509.NewCertPool()
	roots.AddCert(target.Certificate())
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	in := ProxyConfigInput{Enabled: true, ProxyURL: proxy.URL}
	result := s.TestProxyConfig(context.Background(), &in, "https://example.com")
	if !result.OK || result.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("target site response was treated as a proxy failure: %+v", result)
	}
}
