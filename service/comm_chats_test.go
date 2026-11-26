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
