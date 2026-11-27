package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func nextWorkbenchEvent(t *testing.T, events <-chan WorkbenchEvent) WorkbenchEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(time.Second):
		t.Fatal("未收到工作台事件")
		return WorkbenchEvent{}
	}
}

func TestFeishuEventRoutesToChildAndKeepsColdHistory(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"tenant_test","expire":7200}`)
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/im/v1/messages/om_reply":
			if r.Header.Get("Authorization") != "Bearer tenant_test" {
				t.Errorf("事件补拉未使用应用令牌: %s", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"message_id":"om_reply","root_id":"om_root","msg_type":"text","create_time":"1700000001000","body":{"content":"{\"text\":\"补拉内容\"}"}}]}}`)
		default:
			t.Errorf("处理事件时发出了意外请求: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "test-secret"
	cfg.Feishu.BaseURL = upstream.URL

	if err := svc.projectStore.SaveProject(&model.Project{ID: "child", Name: "子项目", GroupChatID: "oc_child"}); err != nil {
		t.Fatal(err)
	}
	child, _, err := svc.ProjectService("child")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	addRemoteConv(t, child.store, "conv_child", "om_root", "omt_child", at)
	events, unsubscribe := svc.SubscribeEvents()
	defer unsubscribe()

	svc.handleFeishuMessage(feishu.ReceivedMessage{ChatID: "oc_child", MessageID: "om_reply", RootID: "om_root"})
	event := nextWorkbenchEvent(t, events)
	if event.Type != "message" || event.ProjectID != "child" || event.ConvID != "conv_child" || event.MsgID != "om_reply" {
		t.Fatalf("子项目事件异常: %+v", event)
	}
	conv := child.store.GetConversationByID("conv_child")
	msgs := child.store.GetMessagesByConversationID(conv.ID)
	if len(msgs) != 1 || msgs[0].Content != "补拉内容" || !conv.HasNew {
		t.Fatalf("事件消息或未读标记未入库: %+v %+v", msgs, conv)
	}
	if _, incremental := incrementalCursor(conv, msgs); incremental {
		t.Fatal("仅通过事件入库的会话仍需补齐历史")
	}

	svc.handleFeishuMessage(feishu.ReceivedMessage{ChatID: "oc_child", MessageID: "om_new_topic"})
	event = nextWorkbenchEvent(t, events)
	if event.Type != "conv_list" || event.ProjectID != "child" || !child.topicDirty {
		t.Fatalf("新话题未标记子项目列表待刷新: %+v", event)
	}
}

func TestRefreshActiveBotStatusCard(t *testing.T) {
	for _, mode := range []string{"event", "incremental"} {
		t.Run(mode, func(t *testing.T) {
			svc, store, cfg := newMockServiceWithCfg(t)
			now := time.Now().Truncate(time.Millisecond)
			cardAt := now.Add(-5 * time.Minute)
			mux := http.NewServeMux()
			mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"tenant_test","expire":7200}`)
			})
			mux.HandleFunc("/open-apis/im/v1/messages/", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer tenant_test" {
					t.Errorf("expected tenant token, got %s", r.Header.Get("Authorization"))
				}
				var id, msgType, sender, content string
				var at time.Time
				switch r.URL.Path {
				case "/open-apis/im/v1/messages/om_reply":
					id, msgType, sender, at = "om_reply", "text", "user", now
					content = `{"text":"最终回复"}`
				case "/open-apis/im/v1/messages/om_card":
					id, msgType, sender, at = "om_card", "interactive", "app", cardAt
					content = `{"header":{"template":"green","title":{"content":"✅ Codex · 运行结束"}}}`
				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
					return
				}
				item := map[string]any{
					"message_id": id, "msg_type": msgType, "create_time": strconv.FormatInt(at.UnixMilli(), 10),
					"sender": map[string]string{"id": "sender", "sender_type": sender},
					"body":   map[string]string{"content": content},
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{item}}}); err != nil {
					t.Error(err)
				}
			})
			upstream := httptest.NewServer(mux)
			defer upstream.Close()
			cfg.Server.Mock = false
			cfg.Feishu.AppSecret = "test-secret"
			cfg.Feishu.BaseURL = upstream.URL

			const convID = "conv_card"
			addRemoteConv(t, store, convID, "om_root", "omt_card", cardAt)
			if _, err := store.MergeConversationMessages(convID, []*model.Message{
				{ID: "om_expired", CreatedAt: now.Add(-16 * time.Minute), SenderType: "bot", IsCard: true, Content: "排队"},
				{ID: "om_card", CreatedAt: cardAt, SenderType: "bot", MsgType: "interactive", Content: "**🤖 Codex · 运行中**", CardTemplate: "blue"},
				{ID: "om_recent", CreatedAt: now, SenderType: "bot", IsCard: true, Content: "运行结束"},
			}); err != nil {
				t.Fatal(err)
			}
			events, unsubscribe := svc.SubscribeEvents()
			defer unsubscribe()
			if mode == "event" {
				event := feishu.ReceivedMessage{ChatID: "oc_mock", RootID: "om_root", MessageID: "om_reply"}
				svc.applyFeishuMessage(event)
				if got := nextWorkbenchEvent(t, events); got.Type != "message" || got.MsgID != "om_reply" {
					t.Fatalf("unexpected reply event: %+v", got)
				}
			} else {
				svc.fetchThreadIncremental = func(_, _ string, since time.Time, _ bool) ([]*model.Message, error) {
					if !since.Equal(now.Add(-2*time.Minute)) || !cardAt.Before(since) {
						t.Errorf("expected card before incremental cursor, card=%v cursor=%v", cardAt, since)
					}
					return nil, nil
				}
				if _, syncing := svc.GetConversationMessages(convID, ""); !syncing {
					t.Fatal("expected incremental sync")
				}
				waitThreadIdle(t, svc, convID)
			}
			if got := nextWorkbenchEvent(t, events); got.Type != "message" || got.ConvID != convID || got.MsgID != "om_card" {
				t.Fatalf("unexpected refreshed card event: %+v", got)
			}
			msgs := store.GetMessagesByConversationID(convID)
			if card := msgs[1]; card.FeishuMsgID != "om_card" || card.Content != "**✅ Codex · 运行结束**" || card.CardTemplate != "green" {
				t.Fatalf("expected updated card in place, got %+v", card)
			}
			if mode == "event" {
				svc.applyFeishuMessage(feishu.ReceivedMessage{ChatID: "oc_mock", RootID: "om_root", MessageID: "om_reply"})
				select {
				case got := <-events:
					t.Fatalf("unchanged messages should not publish an event: %+v", got)
				default:
				}
			}
		})
	}
}
