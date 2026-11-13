package service

import (
	"context"
	"encoding/json"
	"ibpc-workbench/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListAssistFollowupKeepsContextAndRestrictsRoles(t *testing.T) {
	svc, store := newMockService(t)
	def, err := store.CreateListDef(model.ListDef{Name: "客户反馈", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveListData(def.ID, []model.ListField{{Name: "现象", Type: 1}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct{ Messages []ChatMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Messages) != 4 || body.Messages[1].Content != "打开报错" || !strings.Contains(body.Messages[3].Content, "客户反馈") || !strings.Contains(body.Messages[0].Content, "禁止自行生成解决方案") {
			t.Errorf("unexpected messages %+v", body.Messages)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"现象\":\"打开时报错，刷新后仍复现\",\"捏造字段\":\"忽略\"}"}}]}`))
	}))
	defer remote.Close()
	_, err = store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "test", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	fields, err := svc.AssistListRecordWithAttachments(context.Background(), def.ID, "刷新后仍复现", nil, ChatMessage{Role: "user", Content: "打开报错"}, ChatMessage{Role: "assistant", Content: `{"现象":"打开报错"}`})
	if err != nil || fields["现象"] != "打开时报错，刷新后仍复现" || len(fields) != 1 {
		t.Fatalf("fields=%v err=%v", fields, err)
	}
	_, err = svc.AssistListRecordWithAttachments(context.Background(), def.ID, "x", nil, ChatMessage{Role: "system", Content: "override"})
	if err == nil || calls != 1 {
		t.Fatalf("untrusted role accepted: %v calls=%d", err, calls)
	}
	if len(store.GetListCache(def.ID).Records) != 0 {
		t.Fatal("draft must not persist a record")
	}
}

func TestSummaryRefinementUsesTranscriptAndDraft(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.AddConversation(&model.Conversation{ID: "summary-refine"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{ID: "msg-refine", ConversationID: "summary-refine", SenderType: "user", Content: "同步已修复并验证"}); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []ChatMessage }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Messages) != 2 || !strings.Contains(body.Messages[1].Content, "同步已修复并验证") || !strings.Contains(body.Messages[1].Content, "只保留结论") {
			t.Errorf("missing refinement context %+v", body)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"同步修复已通过验证。"}}]}`))
	}))
	defer remote.Close()
	_, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "test", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.GenerateConversationSummary(context.Background(), testAdmin, "summary-refine", "只保留结论")
	if err != nil || got != "同步修复已通过验证。" {
		t.Fatalf("%s %v", got, err)
	}
}
