package feishu

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

func TestCommChatBotHistoryAndResource(t *testing.T) {
	const chat = "oc_comm"
	makeItem := func(id, chatID, kind, content string) map[string]any {
		return map[string]any{
			"message_id": id, "chat_id": chatID, "msg_type": kind, "create_time": "1700000000000",
			"sender": map[string]string{"id": "ou_sender", "sender_type": "user"},
			"body":   map[string]string{"content": content},
		}
	}
	merge := makeItem("om_merge", chat, "merge_forward", "{}")
	child := makeItem("om_child", "", "file", `{"file_key":"file_pdf","file_name":"验收说明.pdf"}`)
	child["upper_message_id"] = "om_merge"
	var expectPersonal atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tenant_access_token/internal") {
			if expectPersonal.Load() {
				t.Error("personal history requested an app token")
			}
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"bot","expire":7200}`)
			return
		}
		auth := r.Header.Get("Authorization")
		wantAuth := "Bearer bot"
		if expectPersonal.Load() {
			wantAuth = "Bearer personal"
		}
		if auth != wantAuth {
			t.Errorf("unexpected auth %q, want %q", auth, wantAuth)
		}
		var data map[string]any
		switch r.URL.Path {
		case "/open-apis/im/v1/chats":
			if r.URL.Query().Get("page_token") == "" {
				data = map[string]any{"items": []ChatInfo{{ChatID: chat}}, "page_token": "p2", "has_more": true}
			} else {
				data = map[string]any{"items": []ChatInfo{{ChatID: "oc_other"}}}
			}
		case "/open-apis/im/v1/messages":
			q := r.URL.Query()
			if q.Get("container_id") != chat || q.Get("container_id_type") != "chat" ||
				q.Get("sort_type") != "ByCreateTimeDesc" || q.Get("card_msg_content_type") != "user_card_content" ||
				q.Get("page_token") != "p2" || q.Get("page_size") != "50" {
				t.Errorf("unexpected history query %v", q)
			}
			data = map[string]any{"items": []any{
				makeItem("om_post", chat, "post", `{"zh_cn":{"content":[[{"tag":"img","image_key":"img_one"},{"tag":"a","text":"交付计划","href":"https://test.feishu.cn/bitable/DeliveryPlan"},{"tag":"a","text":"重复","href":"https://test.feishu.cn/bitable/DeliveryPlan"}]]}}`),
				makeItem("om_card", chat, "interactive", `{"elements":[{"tag":"img","img_key":"img_card"},{"tag":"markdown","content":"[设计评审](https://team.larkoffice.com/wiki/DesignReview)"},{"tag":"action","actions":[{"tag":"button","text":{"content":"工作表"},"multi_url":{"url":"https://test.feishu.cn/sheets/SheetToken","pc_url":"https://test.feishu.cn/sheets/SheetToken"}}]}]}`),
				makeItem("om_media", chat, "media", `{"file_key":"file_slides","file_name":"slides.pptx"}`),
				makeItem("om_other", "oc_other", "text", `{"text":"other chat"}`), merge,
			}, "has_more": true, "page_token": "p3"}
		case "/open-apis/im/v1/messages/om_merge":
			data = map[string]any{"items": []any{merge, child}}
		case "/open-apis/im/v1/messages/om_merge/resources/file_pdf":
			if r.URL.Query().Get("type") != "file" {
				t.Errorf("wrong resource type: %s", r.URL)
			}
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(w, "%PDF-1.4")
			return
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer server.Close()
	cfg := &config.AppConfig{Feishu: config.FeishuConfig{BaseURL: server.URL, AppID: "cli_test", AppSecret: "secret"}}
	im := NewIMService(NewClient(cfg), cfg)
	chats, err := im.ListBotChats()
	if err != nil || len(chats) != 2 || chats[1].ChatID != "oc_other" {
		t.Fatalf("chats = %+v, %v", chats, err)
	}
	checkHistory := func(
		history func(string, string, int) ([]model.CommChatMessage, bool, string, error),
		verify func(string, string) (bool, error),
		download func(string, string, string) ([]byte, string, error),
	) {
		t.Helper()
		msgs, more, next, err := history(chat, "p2", 50)
		if err != nil || len(msgs) != 4 || !more || next != "p3" {
			t.Fatalf("history = %+v, %v, %q, %v", msgs, more, next, err)
		}
		post, card, media, forwarded := msgs[0], msgs[1], msgs[2], msgs[3]
		if post.SenderID != "ou_sender" || post.ChatID != chat ||
			len(post.Files) != 2 || post.Files[0].Kind != "image" || post.Files[1].Type != "bitable" || post.Files[1].Name != "交付计划" {
			t.Fatalf("post = %+v", post)
		}
		if len(card.Files) != 3 || card.Files[0].Kind != "image" || card.Files[1].Type != "wiki" || card.Files[2].Name != "工作表" || card.Files[2].Type != "sheet" {
			t.Fatalf("card = %+v", card)
		}
		if len(media.Files) != 1 || media.Files[0].Type != "ppt" {
			t.Fatalf("media = %+v", media)
		}
		if len(forwarded.Files) != 1 || forwarded.Files[0].Name != "验收说明.pdf" ||
			!strings.Contains(forwarded.Files[0].URL, "/om_merge/resources/file_pdf?name=") ||
			!strings.Contains(forwarded.Content, forwarded.Files[0].URL) {
			t.Fatalf("forward = %+v", forwarded)
		}
		for _, tc := range []struct {
			chat, msg string
			want      bool
		}{{chat, "om_merge", true}, {"oc_other", "om_merge", false}, {chat, "..", false}} {
			if ok, err := verify(tc.chat, tc.msg); err != nil || ok != tc.want {
				t.Errorf("ownership %+v: %v, %v", tc, ok, err)
			}
		}
		data, contentType, err := download("om_merge", "file_pdf", "file")
		if err != nil || string(data) != "%PDF-1.4" || contentType != "application/pdf" {
			t.Fatalf("resource = %q, %q, %v", data, contentType, err)
		}
	}
	checkHistory(im.FetchChatMessages, im.VerifyMessageInChat, im.DownloadResourceAsBot)
	im.client.SetUserAuth(&model.FeishuUserAuth{AccessToken: "personal", ExpiresAt: time.Now().Add(time.Hour)})
	expectPersonal.Store(true)
	checkHistory(im.FetchChatMessagesAsUser, im.VerifyMessageInChatAsUser, im.DownloadMessageResource)

}

func TestCommChatPreservesMarkupAndReply(t *testing.T) {
	msg := NewCommChatMessage("oc_test", &model.Message{
		FeishuMsgID: "om_reply", ReplyTo: "om_parent", MsgType: "post",
		Content: "<p>类型 <T><br>标签 <div></p><p>保留 XML <item/></p>",
	})
	if msg.ReplyTo != "om_parent" || msg.Content != "类型 <T>\n标签 <div>\n\n保留 XML <item/>" {
		t.Fatalf("reply or markup lost: %+v", msg)
	}
}

func TestSearchUserChatsSinglePage(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer personal" || q.Get("page_size") != "50" || q.Has("page_token") {
			t.Errorf("unexpected search request %s, auth %q", r.URL, r.Header.Get("Authorization"))
		}
		switch q.Get("query") {
		case "研发 A&B":
			if r.URL.Path != "/open-apis/im/v1/chats/search" {
				t.Errorf("keyword search path %s", r.URL.Path)
			}
		case "":
			if r.URL.Path != "/open-apis/im/v1/chats" {
				t.Errorf("empty search path %s", r.URL.Path)
			}
		case "权限":
			io.WriteString(w, `{"code":99991679,"msg":"scope required"}`)
			return
		default:
			t.Errorf("unexpected keyword %s", r.URL)
		}
		io.WriteString(w, `{"code":0,"data":{"items":[{"chat_id":"oc_search","name":"研发 A&B"}],"has_more":true,"page_token":"ignored"}}`)
	}))
	defer server.Close()
	cfg := &config.AppConfig{Feishu: config.FeishuConfig{BaseURL: server.URL}}
	client := NewClient(cfg)
	im := NewIMService(client, cfg)
	if _, err := im.SearchUserChats(""); !errors.Is(err, ErrUserAuthRequired) {
		t.Fatalf("missing auth: %v", err)
	}
	client.SetUserAuth(&model.FeishuUserAuth{AccessToken: "personal", ExpiresAt: time.Now().Add(time.Hour)})
	for _, keyword := range []string{" 研发 A&B ", "   "} {
		chats, err := im.SearchUserChats(keyword)
		if err != nil || len(chats) != 1 || chats[0].ChatID != "oc_search" {
			t.Fatalf("query %q: %v, %v", keyword, chats, err)
		}
	}
	if _, err := im.SearchUserChats("权限"); !IsMissingScopeError(err) {
		t.Fatalf("missing scope: %v", err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("made %d requests, want three single pages", got)
	}
}
