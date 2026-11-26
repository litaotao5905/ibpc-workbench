package service

import (
	"io"
	"net/http"
	"net/http/httptest"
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
