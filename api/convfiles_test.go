package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestContentDisposition(t *testing.T) {
	cases := []struct{ ct, name, want string }{
		{"application/octet-stream", "方案 v1.xlsx", `attachment; filename="____ v1.xlsx"; filename*=UTF-8''%E6%96%B9%E6%A1%88%20v1.xlsx`},
		{"application/pdf", "说明.pdf", `attachment; filename="______.pdf"; filename*=UTF-8''%E8%AF%B4%E6%98%8E.pdf`},
		{"image/png", "a;b\".png", `inline; filename="a__.png"; filename*=UTF-8''a%3Bb%22.png`},
	}
	for _, c := range cases {
		got := contentDisposition(c.ct, c.name)
		if !strings.HasPrefix(c.want, strings.SplitN(got, ";", 2)[0]) || !strings.HasSuffix(got, strings.SplitN(c.want, "filename*=", 2)[1]) {
			t.Errorf("contentDisposition(%q,%q) = %s, want %s", c.ct, c.name, got, c.want)
		}
		if strings.ContainsAny(strings.SplitN(got, "filename*=", 2)[0], "方说") {
			t.Errorf("ASCII 兜底文件名含非 ASCII: %s", got)
		}
	}
}

func TestConversationFilesAPIAndDownload(t *testing.T) {
	pdf := []byte("%PDF-1.4\n%test")
	var calls int32
	feishuMux := http.NewServeMux()
	feishuMux.HandleFunc("/open-apis/im/v1/messages/om_pdf/resources/file_pdf", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write(pdf)
	})
	feishuSrv := httptest.NewServer(feishuMux)
	defer feishuSrv.Close()
	mux, _ := newResourceTestServer(t, feishuSrv.URL)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	type item struct {
		Kind        string `json:"kind"`
		Type        string `json:"type"`
		Name        string `json:"name"`
		URL         string `json:"url"`
		MessageID   string `json:"message_id"`
		SenderName  string `json:"sender_name"`
		Occurrences int    `json:"occurrences"`
	}
	list := func(conv string) []item {
		w := get("/api/conversations/" + conv + "/files")
		if w.Code != http.StatusOK {
			t.Fatalf("files 接口 %s: %d %s", conv, w.Code, w.Body.String())
		}
		var resp struct {
			Code int    `json:"code"`
			Data []item `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Data == nil {
			t.Fatalf("解析失败 %v %s", err, w.Body.String())
		}
		return resp.Data
	}

	// conv_c：重复链接合并、倒序（链接最近一次 m_c3 在前，PDF 次之）
	got := list("conv_c")
	if len(got) != 2 {
		t.Fatalf("conv_c 文件 = %+v", got)
	}
	if l := got[0]; l.Kind != "link" || l.Type != "docx" || l.URL != "https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d" ||
		l.MessageID != "m_c3" || l.SenderName != "呆呆鸟" || l.Occurrences != 2 || l.Name != "设计稿" {
		t.Errorf("链接 = %+v", l)
	}
	p := got[1]
	if p.Kind != "file" || p.Type != "pdf" || p.Name != "需求 说明.pdf" || !strings.HasPrefix(p.URL, "/api/conversations/conv_c/messages/om_pdf/resources/file_pdf?type=file&name=") {
		t.Fatalf("PDF = %+v", p)
	}

	// PDF 下载：inline + application/pdf + UTF-8 文件名；第二次命中缓存
	for i := 0; i < 2; i++ {
		w := get(p.URL)
		if w.Code != http.StatusOK || w.Body.String() != string(pdf) {
			t.Fatalf("PDF 下载: %d %s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/pdf" {
			t.Errorf("PDF Content-Type = %q", ct)
		}
		cd := w.Header().Get("Content-Disposition")
		if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "filename*=UTF-8''%E9%9C%80%E6%B1%82%20%E8%AF%B4%E6%98%8E.pdf") {
			t.Errorf("PDF Content-Disposition = %q", cd)
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("PDF 也应带 sandbox")
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("飞书下载次数 = %d, want 1", n)
	}
	// 权限：别的会话不能借道下载该附件
	if w := get("/api/conversations/conv_a/messages/om_pdf/resources/file_pdf?type=file"); w.Code != http.StatusNotFound {
		t.Errorf("跨会话下载应 404，实际 %d", w.Code)
	}

	// conv_a：文件在前、图片在后
	got = list("conv_a")
	if len(got) != 2 || got[0].Kind != "file" || got[0].Type != "word" || got[1].Kind != "image" ||
		!strings.HasPrefix(got[1].URL, "/api/conversations/conv_a/messages/om_img/resources/img_ok?type=image") {
		t.Errorf("conv_a 文件 = %+v", got)
	}
	// 空会话：空数组（非 null）
	if w := get("/api/conversations/conv_b/files"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Errorf("空会话: %d %s", w.Code, w.Body.String())
	}
	if w := get("/api/conversations/conv_none/files"); w.Code != http.StatusNotFound {
		t.Errorf("不存在会话应 404，实际 %d", w.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/conv_a/files", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST 应 405，实际 %d", w.Code)
	}
}

// 未登录不能看文件列表、不能下载附件
func TestConversationFilesRequireLogin(t *testing.T) {
	_, mux, _, _ := newAuthStack(t, false)
	for _, p := range []string{"/api/conversations/conv_a/files", "/api/conversations/conv_a/messages/om_pdf/resources/file_pdf?type=file"} {
		if w := do(mux, http.MethodGet, p, "", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s 未登录应 401，实际 %d", p, w.Code)
		}
	}
}
