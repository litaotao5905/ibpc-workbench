package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

// newResourceTestServer 构造指向模拟飞书的服务（已完成个人授权），并预置两个会话：
// conv_a 含图片消息 om_img（图片 img_ok）与文件消息 om_file；conv_b 为另一个会话
func newResourceTestServer(t *testing.T, feishuURL string) (*http.ServeMux, string) {
	t.Helper()
	mux, dir, _ := newResourceStack(t, feishuURL)
	return mux, dir
}

func newResourceStack(t *testing.T, feishuURL string) (*http.ServeMux, string, *Handler) {
	t.Helper()
	tempDir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:8099", DataDir: tempDir},
		Feishu: config.FeishuConfig{BaseURL: feishuURL, AppID: "cli_test", MyUserName: "李涛涛"},
		Bitable: config.BitableConfig{
			FieldMapping: config.FieldMapping{Status: "开发状态"},
		},
	}
	store, err := storage.NewStore(tempDir)
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{
		AccessToken: "u-test", ExpiresAt: time.Now().Add(time.Hour),
		RefreshToken: "u-rt", RefreshExpireAt: time.Now().Add(24 * time.Hour), AuthType: "oauth", AuthorizedAt: time.Now(),
	}); err != nil {
		t.Fatalf("预置授权失败: %v", err)
	}
	now := time.Now()
	for _, id := range []string{"conv_a", "conv_b"} {
		if err := store.AddConversation(&model.Conversation{ID: id, RootMessageID: "om_test_" + id, Status: "active", CreatedAt: now, LastMessageAt: now}); err != nil {
			t.Fatalf("添加会话失败: %v", err)
		}
	}
	if _, err := store.MergeConversationMessages("conv_a", []*model.Message{
		{ID: "om_img", FeishuMsgID: "om_img", SenderType: "user", MsgType: "image", CreatedAt: now,
			Content: "![图片](feishu-res://image/om_img/img_ok)"},
		{ID: "om_file", FeishuMsgID: "om_file", SenderType: "user", MsgType: "file", CreatedAt: now.Add(time.Second),
			Content: "[📎 方案.docx](feishu-res://file/om_file/file_ok?name=%E6%96%B9%E6%A1%88.docx)"},
	}); err != nil {
		t.Fatalf("预置消息失败: %v", err)
	}
	// conv_c：文件页签用（重复的飞书链接、PDF 附件）
	if err := store.AddConversation(&model.Conversation{ID: "conv_c", RootMessageID: "om_test_conv_c", Status: "active", CreatedAt: now, LastMessageAt: now}); err != nil {
		t.Fatalf("添加会话失败: %v", err)
	}
	if _, err := store.MergeConversationMessages("conv_c", []*model.Message{
		{ID: "m_c1", FeishuMsgID: "om_c1", SenderType: "user", SenderName: "张三", MsgType: "post", CreatedAt: now,
			Content: "[设计稿](https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d?from=im)"},
		{ID: "om_pdf", FeishuMsgID: "om_pdf", SenderType: "user", SenderName: "李四", MsgType: "file", CreatedAt: now.Add(time.Second),
			Content: "[📎 需求 说明.pdf](feishu-res://file/om_pdf/file_pdf?name=%E9%9C%80%E6%B1%82+%E8%AF%B4%E6%98%8E.pdf)"},
		{ID: "m_c3", FeishuMsgID: "om_c3", SenderType: "bot", SenderName: "呆呆鸟", MsgType: "text", CreatedAt: now.Add(2 * time.Second),
			Content: "再看 https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d#h1"},
	}); err != nil {
		t.Fatalf("预置消息失败: %v", err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	h.checkChatMember = func(string, string) error { return nil } // resource-proxy tests do not test group membership
	grantTestAdmin(h, &model.FeishuUserAuth{
		AccessToken: "u-test", ExpiresAt: time.Now().Add(time.Hour),
		RefreshToken: "u-rt", RefreshExpireAt: time.Now().Add(24 * time.Hour), AuthType: "oauth", AuthorizedAt: time.Now(),
	})
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return mux, tempDir, h
}

func TestMessageResourceProxy(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	var imgCalls, fileCalls int32
	feishuMux := http.NewServeMux()
	feishuMux.HandleFunc("/open-apis/im/v1/messages/om_img/resources/img_ok", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&imgCalls, 1)
		if r.Header.Get("Authorization") != "Bearer u-test" || r.URL.Query().Get("type") != "image" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	feishuMux.HandleFunc("/open-apis/im/v1/messages/om_file/resources/file_ok", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fileCalls, 1)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
	})
	feishuSrv := httptest.NewServer(feishuMux)
	defer feishuSrv.Close()

	mux, dataDir := newResourceTestServer(t, feishuSrv.URL)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// 1. 首次请求：从飞书下载并缓存
	imgURL := "/api/conversations/conv_a/messages/om_img/resources/img_ok?type=image"
	w := get(imgURL)
	if w.Code != http.StatusOK || w.Body.String() != string(png) {
		t.Fatalf("图片代理失败: %d %q", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, max-age=3600", cc)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("图片应内联预览，Content-Disposition = %q", cd)
	}
	// 缓存文件：目录 0700、文件 0600
	entries, err := os.ReadDir(filepath.Join(dataDir, "media"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("缓存目录异常: %v %v", err, entries)
	}
	if st, _ := os.Stat(filepath.Join(dataDir, "media")); st.Mode().Perm() != 0o700 {
		t.Errorf("media 目录权限 = %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(filepath.Join(dataDir, "media", entries[0].Name())); st.Mode().Perm() != 0o600 {
		t.Errorf("缓存文件权限 = %v", st.Mode().Perm())
	}

	// 2. 第二次请求命中缓存，不再请求飞书
	w = get(imgURL)
	if w.Code != http.StatusOK || w.Body.String() != string(png) {
		t.Fatalf("缓存命中返回异常: %d", w.Code)
	}
	if n := atomic.LoadInt32(&imgCalls); n != 1 {
		t.Errorf("飞书下载次数 = %d, want 1（第二次应命中缓存）", n)
	}

	// 3. 消息不属于该会话 / key 未被消息引用 / 会话不存在 → 404，且不请求飞书
	for _, p := range []string{
		"/api/conversations/conv_b/messages/om_img/resources/img_ok?type=image",
		"/api/conversations/conv_a/messages/om_img/resources/img_other?type=image",
		"/api/conversations/conv_a/messages/om_img/resources/img_ok?type=file",
		"/api/conversations/conv_none/messages/om_img/resources/img_ok?type=image",
	} {
		if w := get(p); w.Code != http.StatusNotFound {
			t.Errorf("%s 期望 404，实际 %d", p, w.Code)
		}
	}
	if n := atomic.LoadInt32(&imgCalls); n != 1 {
		t.Errorf("越权请求不应访问飞书，下载次数 = %d", n)
	}

	// 4. 非法参数 → 400
	if w := get("/api/conversations/conv_a/messages/om_img/resources/img_ok?type=video"); w.Code != http.StatusBadRequest {
		t.Errorf("非法 type 期望 400，实际 %d", w.Code)
	}

	// 5. 文件：一律 octet-stream + attachment（防止把 HTML 当页面同源打开）
	w = get("/api/conversations/conv_a/messages/om_file/resources/file_ok?type=file&name=%E6%96%B9%E6%A1%88.docx")
	if w.Code != http.StatusOK {
		t.Fatalf("文件代理失败: %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("文件 Content-Type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "filename") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("缺少 nosniff")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("文件下载 Cache-Control = %q, want private, no-store", cc)
	}

	// 6. 写方法不允许
	req := httptest.NewRequest(http.MethodPost, imgURL, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req)
	if w2.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST 期望 405，实际 %d", w2.Code)
	}
}

// 消息列表输出时，资源占位引用改写为本会话的代理地址
func TestConversationMessages_RewritesResourceURLs(t *testing.T) {
	mux, _ := newResourceTestServer(t, "http://127.0.0.1:1")
	req := httptest.NewRequest(http.MethodGet, "/api/conversations/conv_a/messages", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("获取消息失败: %d %s", w.Code, body)
	}
	for _, want := range []string{
		"![图片](/api/conversations/conv_a/messages/om_img/resources/img_ok?type=image)",
		"(/api/conversations/conv_a/messages/om_file/resources/file_ok?type=file\\u0026name=%E6%96%B9%E6%A1%88.docx)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("响应缺少 %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "feishu-res://") {
		t.Errorf("响应中不应残留占位引用:\n%s", body)
	}
}

// 回归（问题56）：后台同步持有着 actorMu 时，已落盘缓存的媒体/图片资源必须立即返回，不能在令牌锁上排队。
func TestCachedMessageResource_NotBlockedByActorLock(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	var imgCalls int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&imgCalls, 1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer feishuSrv.Close()

	tempDir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:8099", DataDir: tempDir},
		Feishu: config.FeishuConfig{BaseURL: feishuSrv.URL, AppID: "cli_test", MyUserName: "李涛涛"},
		Bitable: config.BitableConfig{
			FieldMapping: config.FieldMapping{Status: "开发状态"},
		},
	}
	store, err := storage.NewStore(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{
		AccessToken: "u-test", ExpiresAt: time.Now().Add(time.Hour),
		RefreshToken: "u-rt", RefreshExpireAt: time.Now().Add(24 * time.Hour), AuthType: "oauth", AuthorizedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.AddConversation(&model.Conversation{ID: "conv_lock", RootMessageID: "om_lock", Status: "active", CreatedAt: now, LastMessageAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergeConversationMessages("conv_lock", []*model.Message{
		{ID: "om_lock_img", FeishuMsgID: "om_lock_img", SenderType: "user", MsgType: "image", CreatedAt: now,
			Content: "![图](feishu-res://image/om_lock_img/img_lock)"},
	}); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	h.checkChatMember = func(string, string) error { return nil } // resource-proxy tests do not test group membership
	grantTestAdmin(h, &model.FeishuUserAuth{
		AccessToken: "u-test", ExpiresAt: time.Now().Add(time.Hour),
		RefreshToken: "u-rt", RefreshExpireAt: time.Now().Add(24 * time.Hour), AuthType: "oauth", AuthorizedAt: time.Now(),
	})
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	imgURL := "/api/conversations/conv_lock/messages/om_lock_img/resources/img_lock?type=image"
	// 预热缓存
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, imgURL, nil))
	if w.Code != http.StatusOK || atomic.LoadInt32(&imgCalls) != 1 {
		t.Fatalf("预热失败: code=%d calls=%d", w.Code, imgCalls)
	}

	// 占住 actorMu
	release := make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unlock)
	started := make(chan struct{})
	go func() {
		svc.WithActor("ou_blocker", func() {
			close(started)
			<-release
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("未能占住飞书令牌锁")
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, imgURL, nil))
		done <- rec
	}()
	select {
	case got := <-done:
		if got.Code != http.StatusOK || got.Body.String() != string(png) {
			t.Fatalf("命中缓存响应异常: %d %q", got.Code, got.Body.String())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("已缓存图片被飞书令牌锁堵住")
	}
	unlock()
}

func TestColdMediaHEADReleasesActor(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte("content"))
	}))
	defer upstream.Close()
	mux, _, h := newResourceStack(t, upstream.URL)
	for _, path := range []string{"/api/media-proxy?url=https://open.feishu.cn/open-apis/drive/v1/files/headtest/download", "/api/conversations/conv_a/messages/om_img/resources/img_ok?type=image"} {
		done := make(chan struct{})
		w := httptest.NewRecorder()
		go func() {
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodHead, path, nil))
			h.svc.WithActor(model.SeedAdminOpenID, func() {})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("HEAD or following WithActor blocked: %s", path)
		}
		if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "7" {
			t.Fatalf("HEAD %s: %d %s %v", path, w.Code, w.Body.String(), w.Header())
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("downloads = %d", calls.Load())
	}
}
