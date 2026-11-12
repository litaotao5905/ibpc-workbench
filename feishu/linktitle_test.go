package feishu

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestParseFeishuLink(t *testing.T) {
	cases := map[string]FeishuLink{
		"https://u0vocx8xrmg.feishu.cn/docx/M3zOdmW0iopoNhxqBQmchx5cnNe":       {"docx", "M3zOdmW0iopoNhxqBQmchx5cnNe"},
		"https://u0vocx8xrmg.feishu.cn/sheets/HHNGspjwDh3HYXtzB6UcNlI8nwZ?x=1": {"sheet", "HHNGspjwDh3HYXtzB6UcNlI8nwZ"},
		"https://a.feishu.cn/base/LJ5rbQrLKa4cBBsLqElcDIgXn0f":                 {"bitable", "LJ5rbQrLKa4cBBsLqElcDIgXn0f"},
		"https://a.feishu.cn/wiki/Epe4w3bQabcdefgh":                            {"wiki", "Epe4w3bQabcdefgh"},
		"https://a.feishu.cn/file/ADghbF5ulo9hDzxwSu4ccshNnkf":                 {"file", "ADghbF5ulo9hDzxwSu4ccshNnkf"},
		"https://a.feishu.cn/drive/folder/WqoUfd8kFlDCVFdMLjCcjN5rnRg":         {"folder", "WqoUfd8kFlDCVFdMLjCcjN5rnRg"},
	}
	for raw, want := range cases {
		got, ok := ParseFeishuLink(raw)
		if !ok || got != want {
			t.Errorf("%s => %+v %v, want %+v", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"https://example.com/docx/M3zOdmW0iopoNhxqBQmchx5cnNe", "https://a.feishu.cn/docx/x", "ftp://a.feishu.cn/docx/M3zOdmW0iopoNhxqBQmchx5cnNe", "https://a.feishu.cn/"} {
		if _, ok := ParseFeishuLink(bad); ok {
			t.Errorf("should reject %s", bad)
		}
	}
}

func TestResolveLinkTitles_CachePerUser(t *testing.T) {
	var tenantCalls, metaCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&metaCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"metas": []any{map[string]any{"doc_token": "M3zOdmW0iopoNhxqBQmchx5cnNe", "doc_type": "docx", "title": "老BPC Head管理功能梳理"}}}})
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces/get_node", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"node": map[string]any{"title": "百胜资料传送门"}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	doc := "https://x.feishu.cn/docx/M3zOdmW0iopoNhxqBQmchx5cnNe"
	wiki := "https://x.feishu.cn/wiki/Epe4w3bQabcdefgh"
	got := s.ResolveLinkTitles("ou_a", []string{doc, wiki, "https://example.com/a"})
	if got[doc] != "老BPC Head管理功能梳理" || got[wiki] != "百胜资料传送门" || len(got) != 2 {
		t.Fatalf("titles = %v", got)
	}
	s.ResolveLinkTitles("ou_a", []string{doc})
	if n := atomic.LoadInt32(&metaCalls); n != 1 {
		t.Errorf("同一人同一链接应走缓存，实际查了 %d 次", n)
	}
	s.ResolveLinkTitles("ou_b", []string{doc})
	if n := atomic.LoadInt32(&metaCalls); n != 2 {
		t.Errorf("不同人不应共用缓存，实际查了 %d 次", n)
	}
}
