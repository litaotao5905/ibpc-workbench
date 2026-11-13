package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/service"
)

func TestFileResourcePreviewHeadersAndRanges(t *testing.T) {
	for _, test := range []struct{ typ, name, body, disposition, policy string }{
		{"application/pdf", "test.pdf", "%PDF-1.4 sample", "inline", "frame-ancestors 'self'"},
		{"application/octet-stream", "image.svg", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`, "inline", "sandbox"},
		{"application/octet-stream", "fake.svg", "<html>example</html>", "attachment", "sandbox"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/?preview=1", nil)
		req.Header.Set("Range", "bytes=0-3")
		w := httptest.NewRecorder()
		serveFileResource(w, req, &service.MessageResource{ContentType: test.typ, Data: []byte(test.body)}, test.name)
		if w.Code != http.StatusPartialContent || w.Body.String() != test.body[:4] ||
			!strings.HasPrefix(w.Header().Get("Content-Disposition"), test.disposition) ||
			!strings.Contains(w.Header().Get("Content-Security-Policy"), test.policy) {
			t.Errorf("%s: %d %+v %s", test.name, w.Code, w.Header(), w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	serveFileResource(w, httptest.NewRequest(http.MethodGet, "/", nil), &service.MessageResource{
		ContentType: "application/pdf", Data: []byte("%PDF-1.4 sample"),
	}, "original.pdf")
	if !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("original PDF should download")
	}
}

func TestMockLoginRequiresLoopbackPeerAndHost(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()
	for _, test := range []struct {
		peer, host, forwarded string
		status                int
	}{
		{"127.0.0.1:45000", "localhost:8099", "", 200},
		{"[::1]:45000", "[::1]:8099", "", 200},
		{"203.0.113.4:45000", "localhost", "", 403},
		{"127.0.0.2:45000", "localhost", "", 403},
		{"127.0.0.1:45000", "example.test", "", 403},
		{"127.0.0.1:45000", "localhost", "203.0.113.4", 403},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/mock-login", strings.NewReader("{}"))
		req.RemoteAddr, req.Host = test.peer, test.host
		req.Header.Set("Content-Type", "application/json")
		if test.forwarded != "" {
			req.Header.Set("X-Forwarded-For", test.forwarded)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != test.status {
			t.Errorf("%s %s forwarded %q got %d: %s", test.peer, test.host, test.forwarded, w.Code, w.Body.String())
		}
	}
}
