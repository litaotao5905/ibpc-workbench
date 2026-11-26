package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func TestCommChatFilesScanAndGroupIsolation(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	scans := make(chan string, 40)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"bot","expire":7200}`)
		case "/open-apis/im/v1/messages":
			q := r.URL.Query()
			chat, cursor := q.Get("container_id"), q.Get("page_token")
			scans <- chat + ":" + cursor
			page, _ := strconv.Atoi(cursor)
			items := make([]map[string]any, 0)
			for i := 4; i >= 0; i-- { // deliberately disorder timestamps
				content, typ := `{"text":"普通消息"}`, "text"
				if page >= 2 {
					content, typ = `{"file_key":"file_test","file_name":"记录.xlsx"}`, "file"
				}
				items = append(items, map[string]any{
					"message_id": fmt.Sprintf("om_%s_%d_%d", chat, page, i), "chat_id": chat,
					"msg_type": typ, "create_time": strconv.Itoa(1700000000000 - page*10000 - i),
					"body": map[string]string{"content": content},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"items": items, "has_more": page < 7, "page_token": strconv.Itoa(page + 1),
			}})
		case "/open-apis/im/v1/messages/om_event":
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"chat_id":"oc_a","message_id":"om_event","msg_type":"file","create_time":"1700000001000","body":{"content":"{\"file_key\":\"file_event\",\"file_name\":\"通知.docx\"}"}}]}}`)
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "secret"
	cfg.Feishu.BaseURL = upstream.URL

	page, err := svc.CommChatMessages("oc_a", "", true, false)
	if err != nil || len(page.Messages) != 20 || !page.HasMore || page.NextCursor != "6" || len(scans) != 6 {
		t.Fatalf("first scan: rows=%d page=%q more=%v requests=%d err=%v", len(page.Messages), page.NextCursor, page.HasMore, len(scans), err)
	}
	page, err = svc.CommChatMessages("oc_a", page.NextCursor, true, false)
	if err != nil || len(page.Messages) != 30 || page.HasMore || page.NextCursor != "" {
		t.Fatalf("earlier: %+v, %v", page, err)
	}
	for i, msg := range page.Messages {
		if msg.ChatID != "oc_a" || len(msg.Files) != 1 || (i > 0 && msg.CreatedAt.After(page.Messages[i-1].CreatedAt)) {
			t.Fatalf("not filtered, isolated or sorted at %d: %+v", i, msg)
		}
	}
	other, err := svc.CommChatMessages("oc_b", "", false, false)
	if err != nil || len(other.Messages) != 5 || other.Messages[0].ChatID != "oc_b" {
		t.Fatalf("other chat = %+v, %v", other, err)
	}

	for _, pid := range []string{"default", "child"} {
		if err := svc.projectStore.SaveProject(&model.Project{ID: pid, Name: pid, GroupChatID: "oc_collab_" + pid,
			CommChats: []model.CommChat{{ChatID: "oc_a"}}}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, pid := range []string{"default", "child"} {
		if err := svc.accountStore.SaveCommPins(pid, "ou_reader", []model.UserCommPin{{
			ChatID: "oc_a", Name: "A", ReadThrough: now,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	events, unsubscribe := svc.SubscribeEvents()
	defer unsubscribe()
	svc.handleFeishuMessage(feishu.ReceivedMessage{ChatID: "oc_a", MessageID: "om_event"})
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		event := nextWorkbenchEvent(t, events)
		if event.Type != "comm_message" || event.ChatID != "oc_a" || event.MsgID != "om_event" {
			t.Fatalf("event = %+v", event)
		}
		got[event.ProjectID] = true
	}
	if !got["default"] || !got["child"] {
		t.Fatalf("event projects = %+v", got)
	}
	page, err = svc.CommChatMessages("oc_a", "", true, false)
	if err != nil || len(page.Messages) != 31 || page.Messages[0].MessageID != "om_event" {
		t.Fatalf("event missing from cache: rows=%d err=%v", len(page.Messages), err)
	}
	other, err = svc.CommChatMessages("oc_b", "", false, false)
	if err != nil || len(other.Messages) != 5 || strings.Contains(other.Messages[0].MessageID, "oc_a") {
		t.Fatalf("event leaked: %+v", other)
	}
	svc.handleFeishuMessage(feishu.ReceivedMessage{ChatID: "oc_collab_default", MessageID: "om_collab"})
	select {
	case event := <-events:
		t.Fatalf("collab chat published %+v", event)
	default:
	}
}

func TestUserCommPinsArePersonalAndCountMessages(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	cfg.Feishu.GroupChatID = "oc_mock_comm_1"
	candidates, err := svc.ListCommCandidates("ou_me", nil)
	if err != nil || len(candidates) != 1 || candidates[0].ChatID != "oc_mock_comm_2" {
		t.Fatalf("candidates = %+v, %v", candidates, err)
	}
	if commCandidateOK(feishu.ChatInfo{ChatID: "oc_dm", ChatMode: "p2p"}, func(string) bool { return false }) {
		t.Fatal("direct chat was accepted")
	}
	if _, err := svc.SaveUserCommChats("default", "ou_me", []model.CommChat{{ChatID: "oc_mock_comm_1"}}, nil); err != ErrCommChatCollab {
		t.Fatalf("collab pin: %v", err)
	}
	if _, err := svc.SaveUserCommChats("default", "ou_me", []model.CommChat{{ChatID: "oc_dm", Name: "单聊"}}, nil); err != ErrNotChatMember {
		t.Fatalf("direct pin: %v", err)
	}
	if _, err := svc.SaveUserCommChats("default", "ou_me", []model.CommChat{{ChatID: "oc_mock_comm_2", Name: "我的群"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveUserCommChats("default", "ou_other", []model.CommChat{{ChatID: "oc_mock_comm_2", Name: "别人的群"}}, nil); err != nil {
		t.Fatal(err)
	}
	mine, err := svc.ListCommChats("default", "ou_me", nil)
	other, otherErr := svc.ListCommChats("default", "ou_other", nil)
	if err != nil || otherErr != nil || mine[0].Name != "我的群" || other[0].Name != "别人的群" || mine[0].Unread != 0 {
		t.Fatalf("lists mine=%+v other=%+v err=%v %v", mine, other, err, otherErr)
	}
	page, err := svc.CommChatMessages("oc_mock_comm_2", "", false, false)
	if err != nil || len(page.Messages) < 2 {
		t.Fatalf("messages %+v %v", page, err)
	}
	oldest := page.Messages[len(page.Messages)-1]
	unread, err := svc.MarkCommChatRead("default", "ou_me", "oc_mock_comm_2", oldest.MessageID, nil)
	if err != nil || unread != len(page.Messages)-1 {
		t.Fatalf("unread after oldest = %d, %v", unread, err)
	}
	left, err := svc.ListCommChats("default", "ou_me", func(string, string) error { return ErrNotChatMember })
	if err != nil || len(left) != 1 || left[0].InChat || left[0].Unread != 0 || left[0].Name != "我的群" {
		t.Fatalf("left group = %+v, %v", left, err)
	}
	if _, err := svc.CommChatMessages("oc_mock_comm_2", "", true, false); err != nil {
		t.Fatal(err)
	}
	afterFiles, err := svc.ListCommChats("default", "ou_me", nil)
	if err != nil || afterFiles[0].Unread != unread {
		t.Fatalf("file filter changed unread: %+v", afterFiles)
	}
	newest := page.Messages[0]
	unread, err = svc.MarkCommChatRead("default", "ou_me", "oc_mock_comm_2", newest.MessageID, nil)
	if err != nil || unread != 0 {
		t.Fatalf("caught up = %d, %v", unread, err)
	}
	if err := svc.RequireCommChat("default", "ou_me", "oc_mock_comm_2", func(string, string) error { return ErrNotChatMember }); err != ErrNotChatMember {
		t.Fatalf("left member: %v", err)
	}
}

func TestCommChatResourceVerifiesBeforeDownloading(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"bot","expire":7200}`)
		case "/open-apis/im/v1/messages/om_foreign":
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"chat_id":"oc_other","message_id":"om_foreign"}]}}`)
		case "/open-apis/im/v1/messages/om_local":
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"chat_id":"oc_allowed","message_id":"om_local"}]}}`)
		case "/open-apis/im/v1/messages/om_local/resources/img_test":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(mockCommFiles["mock_preview"])
		default:
			t.Errorf("unexpected resource request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "secret"
	cfg.Feishu.BaseURL = upstream.URL

	if _, err := svc.CommChatResource("oc_allowed", "om_foreign", "img_test", "image"); err != ErrResourceNotFound {
		t.Fatalf("cross-chat resource: %v", err)
	}
	res, err := svc.CommChatResource("oc_allowed", "om_local", "img_test", "image")
	if err != nil || res.ContentType != "image/png" || len(res.Data) == 0 {
		t.Fatalf("same-chat resource: %+v, %v", res, err)
	}
}
