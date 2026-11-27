package feishu

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestDynamicProxySharedWithActorClone(t *testing.T) {
	client := NewClient(nil)
	clone := client.CloneForActor(nil)
	proxy := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Hostname() != "open.feishu.cn" {
				t.Errorf("wrong destination: %s", r.URL)
			}
			_, _ = io.WriteString(w, body)
		}))
	}
	first, second := proxy("first"), proxy("second")
	defer first.Close()
	defer second.Close()
	for _, tc := range []struct{ endpoint, want string }{{first.URL, "first"}, {second.URL, "second"}} {
		u, err := url.Parse(tc.endpoint)
		if err != nil {
			t.Fatal(err)
		}
		client.SetProxyFunc(http.ProxyURL(u))
		resp, err := clone.httpClient.Get("http://open.feishu.cn")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(body) != tc.want {
			t.Fatalf("received %q, %v", body, err)
		}
	}
}
