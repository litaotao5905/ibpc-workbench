package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func TestExternalSenderProfilesAcrossProjectsAndRestart(t *testing.T) {
	root, store, cfg := newMockServiceWithCfg(t)
	var complete, negative, roster, fallback atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			io.WriteString(w, `{"code":0,"tenant_access_token":"app","expire":7200}`)
		case "/open-apis/contact/v3/users/ou_external":
			complete.Add(1)
			if auth != "Bearer app" || r.URL.Query().Get("user_id_type") != "open_id" {
				t.Errorf("unexpected contact request %s, %q", r.URL, auth)
			}
			io.WriteString(w, `{"code":0,"data":{"user":{"name":"外部工程师","avatar":{"avatar_240":"https://example.com/240.png","avatar_72":"https://example.com/72.png"}}}}`)
		case "/open-apis/contact/v3/users/ou_roster", "/open-apis/contact/v3/users/ou_unknown":
			if strings.HasSuffix(r.URL.Path, "/ou_unknown") {
				negative.Add(1)
			}
			if auth == "Bearer personal" {
				fallback.Add(1)
			}
			io.WriteString(w, `{"code":99991679,"msg":"scope required"}`)
		case "/open-apis/im/v1/chats/oc_child/members":
			roster.Add(1)
			if auth != "Bearer personal" || r.URL.Query().Get("member_id_type") != "open_id" || r.URL.Query().Get("page_size") != "100" {
				t.Errorf("unexpected roster request %s, %q", r.URL, auth)
			}
			io.WriteString(w, `{"code":0,"data":{"items":[{"member_id":"ou_roster","member_id_type":"open_id","name":"客户成员"}]}}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "secret"
	cfg.Feishu.BaseURL = upstream.URL
	if err := store.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: "ou_viewer", AccessToken: "personal", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := root.projectStore.SaveProject(&model.Project{ID: "child", Name: "Child", GroupChatID: "oc_child"}); err != nil {
		t.Fatal(err)
	}
	child, _, err := root.ProjectService("child")
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent requests in both projects share one upstream lookup per ID.
	var workers sync.WaitGroup
	for _, svc := range []*WorkbenchService{root, child} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			svc.resolveSenderProfiles([]string{"ou_external", "ou_external"}, "oc_child", "ou_viewer")
		}()
	}
	workers.Wait()
	if complete.Load() != 1 {
		t.Fatalf("contact requests = %d", complete.Load())
	}

	// Seed cache rows from before sender resolution existed.
	conv := &model.Conversation{ID: "conv_external", ChatID: "oc_child", CreatorID: "ou_external", CreatorName: "项目协作者"}
	if err := child.store.AddConversation(conv); err != nil {
		t.Fatal(err)
	}
	var history []*model.Message
	for _, id := range []string{"ou_external", "ou_roster", "ou_unknown"} {
		history = append(history, &model.Message{ID: id, SenderID: id, SenderType: "user", SenderName: "项目协作者"})
	}
	if err := child.store.SaveConversationMessages(conv.ID, history); err != nil {
		t.Fatal(err)
	}
	got, _ := child.GetConversationMessages(conv.ID, "ou_viewer")
	if got[0].SenderName != "外部工程师" || got[0].SenderAvatar != "https://example.com/240.png" ||
		got[1].SenderName != "客户成员" || got[1].SenderAvatar != "" ||
		got[2].SenderName != "项目协作者" || got[2].SenderAvatar != "" {
		t.Fatalf("backfill: %+v, %+v, %+v", got[0], got[1], got[2])
	}
	child.GetConversationMessages(conv.ID, "ou_viewer")
	if complete.Load() != 1 || negative.Load() != 2 || fallback.Load() != 2 || roster.Load() != 1 {
		t.Fatalf("complete=%d negative=%d user fallback=%d roster=%d", complete.Load(), negative.Load(), fallback.Load(), roster.Load())
	}
	view := child.store.GetConversationByID(conv.ID)
	child.BackfillConversationCreators([]*model.Conversation{view}, "ou_viewer")
	if view.CreatorName != "外部工程师" || view.CreatorAvatar == "" {
		t.Fatalf("topic creator %+v", view)
	}

	cache := child.commChatBucket("oc_comm")
	cache.lastSync = time.Now()
	cache.messages["om_old"] = model.CommChatMessage{
		MessageID: "om_old", ChatID: "oc_comm", SenderID: "ou_external", SenderName: "项目协作者", SenderType: "user",
	}
	page, err := child.CommChatMessages("oc_comm", "", false, false, "ou_viewer")
	if err != nil || len(page.Messages) != 1 || page.Messages[0].SenderName != "外部工程师" ||
		page.Messages[0].SenderAvatar != "https://example.com/240.png" || cache.messages["om_old"].SenderName != "外部工程师" {
		t.Fatalf("historical comm messages %+v, %v", page, err)
	}

	reopened, err := storage.NewStore(cfg.Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := NewWorkbenchService(cfg, reopened)
	if avatars := restarted.GetUserAvatars(); avatars["ou_external"] != "https://example.com/240.png" || avatars["外部工程师"] == "" {
		t.Fatalf("persisted avatars %+v", avatars)
	}
	if partial := reopened.SenderProfile("ou_roster"); partial.Name != "客户成员" || time.Until(partial.RetryAt) < 59*time.Minute {
		t.Fatalf("name-only profile %+v", partial)
	}
	restarted.resolveSenderProfiles([]string{"ou_unknown", "ou_external"}, "oc_child", "ou_viewer")
	if negative.Load() != 2 || complete.Load() != 1 {
		t.Fatalf("restart ignored TTL: negative=%d complete=%d", negative.Load(), complete.Load())
	}
	childDisk, err := storage.NewStore(child.cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if msgs := childDisk.GetMessagesByConversationID(conv.ID); msgs[0].SenderName != "外部工程师" || msgs[1].SenderName != "客户成员" {
		t.Fatalf("persisted conversation backfill: %+v %+v", msgs[0], msgs[1])
	}
}
