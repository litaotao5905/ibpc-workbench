package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestWithStaticETag(t *testing.T) {
	fsys := fstest.MapFS{"app.js": {Data: []byte("console.log(1)")}, "index.html": {Data: []byte("<html></html>")}}
	h := withStaticETag(http.FileServer(http.FS(fsys)), fsys)
	get := func(path, inm string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if inm != "" {
			r.Header.Set("If-None-Match", inm)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w1 := get("/app.js", "")
	et := w1.Header().Get("ETag")
	if et == "" || w1.Code != 200 || w1.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("first: code=%d etag=%q cc=%q", w1.Code, et, w1.Header().Get("Cache-Control"))
	}
	if w2 := get("/app.js", et); w2.Code != http.StatusNotModified || w2.Body.Len() != 0 {
		t.Fatalf("revalidate: code=%d", w2.Code)
	}
	if w3 := get("/app.js", `"stale"`); w3.Code != 200 {
		t.Fatalf("stale etag must return full body, got %d", w3.Code)
	}
	if get("/", "").Header().Get("ETag") == "" {
		t.Fatal("root should map to index.html etag")
	}
}
