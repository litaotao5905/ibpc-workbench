package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestResolveLinkTitlesUsesActorClientAndBackfillsFiles(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	const token = "scopedTitleDoc01"
	const url = "https://example.feishu.cn/docx/" + token
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/open-apis/drive/v1/files/"+token+"/copy" {
			if r.Header.Get("Authorization") != "Bearer token-a" {
				t.Error("workspace copy used the wrong actor")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"file": map[string]string{"token": "copiedDocToken", "url": url}},
			})
			return
		}
		if r.URL.Path != "/open-apis/drive/v1/metas/batch_query" {
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
		title := r.Header.Get("Authorization")
		switch title {
		case "Bearer token-a", "Bearer token-b":
		default:
			t.Errorf("unexpected authorization: %q", title)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "data": map[string]any{
				"metas": []map[string]string{{"doc_token": token, "doc_type": "docx", "title": title}},
			},
		})
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL, cfg.Server.Mock = remote.URL, false
	openA, openB, openOther := t.Name()+"-a", t.Name()+"-b", t.Name()+"-other"
	for openID, accessToken := range map[string]string{openA: "token-a", openB: "token-b", openOther: "other-token"} {
		err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: openID, AccessToken: accessToken, ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
	}

	// A different request holds the shared client while both title lookups run.
	svc.WithActor(openOther, func() {
		results := make(chan map[string]string, 2)
		for _, openID := range []string{openA, openB} {
			go func() {
				results <- map[string]string{openID: svc.ResolveLinkTitles(Actor{OpenID: openID}, []string{url})[url]}
			}()
		}
		want := map[string]string{openA: "Bearer token-a", openB: "Bearer token-b"}
		for range 2 {
			select {
			case result := <-results:
				for openID, title := range result {
					if title != want[openID] {
						t.Errorf("title for %s = %q, want %q", openID, title, want[openID])
					}
				}
			case <-time.After(2 * time.Second):
				t.Error("title lookup blocked on actorMu")
				return
			}
		}
		if got := svc.ResolveLinkTitles(Actor{OpenID: t.Name() + "-no-auth"}, []string{url}); len(got) != 0 {
			t.Errorf("unauthorized actor got titles: %v", got)
		}
		name, _, err := svc.CopyToWorkspace(Actor{OpenID: openA}, CopyToWorkspaceReq{
			Kind: "link", URL: url, FolderID: "targetFolderToken",
		})
		if err != nil || name != "Bearer token-a" {
			t.Errorf("workspace copy got name %q and error %v", name, err)
		}
	})

	const convID = "link-title-conversation"
	if err := store.AddConversation(&model.Conversation{ID: convID}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{ID: "link-title-message", ConversationID: convID, Content: url + "?view=files", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for openID, want := range map[string]string{openA: "Bearer token-a", openB: "Bearer token-b", openOther: ""} {
		files, err := svc.ConversationFilesForActor(openID, convID)
		if err != nil || len(files) != 1 || files[0].Name != want {
			t.Errorf("files for %s = %+v, %v; want title %q", openID, files, err, want)
		}
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("Feishu calls = %d, want two isolated lookups and one copy", got)
	}
}
