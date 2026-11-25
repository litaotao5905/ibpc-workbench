package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestConversationSearch_LocalReadAuthAndGroupIsolation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "conv_search_api_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tempDir)

	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:8099", DataDir: tempDir, Mock: false},
		Feishu: config.FeishuConfig{AppID: "cli_test", GroupChatID: "oc_project_a", MyUserName: "李涛涛"},
	}
	store, err := storage.NewStore(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddConversation(&model.Conversation{
		ID: "conv_proj_a", ChatID: "oc_project_a", Title: "项目A话题", CreatorName: "张三",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{
		ID: "msg_a1", ConversationID: "conv_proj_a", SenderName: "张三",
		Content: "排查问题：OAuth 回调超时需要重试", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddConversation(&model.Conversation{
		ID: "conv_other_chat", ChatID: "oc_project_b", Title: "项目B机密话题", CreatorName: "李四",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{
		ID: "msg_b1", ConversationID: "conv_other_chat", SenderName: "李四",
		Content: "OAuth 机密密钥不可外泄", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	h.checkChatMember = func(openID, chatID string) error {
		if chatID == "oc_project_a" {
			return nil
		}
		return service.ErrNotChatMember
	}

	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// 1) Unauthenticated request must return 401.
	wUnauth := httptest.NewRecorder()
	mux.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/api/conversation-search?q=OAuth", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search should return 401, got %d", wUnauth.Code)
	}

	// 2) isLocalRead must include /api/conversation-search and not block behind actorMu.
	reqCheck := httptest.NewRequest(http.MethodGet, "/api/conversation-search?q=OAuth", nil)
	if !isLocalRead(reqCheck) {
		t.Fatal("expected /api/conversation-search to be marked as local read")
	}

	// Authorize test user via assumeUser for authenticated API calls.
	grantTestAdmin(h, nil)

	release := make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer unlock()
	locked := make(chan struct{})
	go func() {
		svc.WithActor("ou_blocker", func() {
			close(locked)
			<-release
		})
	}()
	<-locked

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/conversation-search?q=oauth", nil))
		done <- w
	}()
	var got *httptest.ResponseRecorder
	select {
	case got = <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("/api/conversation-search blocked behind actorMu")
	}
	if got.Code != http.StatusOK {
		t.Fatalf("search failed: %d %s", got.Code, got.Body.String())
	}

	var resp struct {
		Code int                             `json:"code"`
		Data []service.ConversationSearchHit `json:"data"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != 0 || len(resp.Data) != 1 || resp.Data[0].ConversationID != "conv_proj_a" {
		t.Fatalf("expected only current group's conv_proj_a hit, got %+v", resp.Data)
	}
	if strings.Contains(got.Body.String(), "conv_other_chat") || strings.Contains(got.Body.String(), "机密密钥") {
		t.Fatalf("search leaked cross-chat conversation: %s", got.Body.String())
	}

	// 3) Empty query returns empty slice with HTTP 200.
	wEmpty := httptest.NewRecorder()
	mux.ServeHTTP(wEmpty, httptest.NewRequest(http.MethodGet, "/api/conversation-search?q=", nil))
	if wEmpty.Code != http.StatusOK {
		t.Fatalf("empty query failed: %d", wEmpty.Code)
	}
	var emptyResp struct {
		Code int                             `json:"code"`
		Data []service.ConversationSearchHit `json:"data"`
	}
	if err := json.Unmarshal(wEmpty.Body.Bytes(), &emptyResp); err != nil || len(emptyResp.Data) != 0 {
		t.Fatalf("expected empty data array, got %s (%v)", wEmpty.Body.String(), err)
	}
}
