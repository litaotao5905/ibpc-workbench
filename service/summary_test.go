package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestConversationSummaryGenerate(t *testing.T) {
	svc, store := newMockService(t)
	const id = "conv-summary"
	if err := store.AddConversation(&model.Conversation{ID: id, DocToken: "private123", DocURL: "https://example.test/docx/private123"}); err != nil {
		t.Fatal(err)
	}
	for i, m := range []model.Message{
		{SenderType: "bot", Content: "修复完成", Thinking: "不应提交的思考", CreatedAt: time.Unix(30, 0)},
		{SenderType: "user", Content: "登录失败 https://example.test/docx/private123", CreatedAt: time.Unix(10, 0)},
		{SenderType: "system", Content: "不应提交的元数据", CreatedAt: time.Unix(20, 0)},
	} {
		m.ID, m.ConversationID = string(rune('a'+i)), id
		if err := store.AddMessage(&m); err != nil {
			t.Fatal(err)
		}
	}

	const want = "根因：登录失败。\n方案：修复登录。\n状态：已完成。"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) != 2 {
			t.Errorf("unexpected AI request: %+v, %v", input, err)
			http.Error(w, "bad input", 400)
			return
		}
		result := want
		if calls.Add(1) == 1 {
			transcript := input.Messages[1].Content
			first, last := strings.Index(transcript, "登录失败"), strings.Index(transcript, "修复完成")
			if first < 0 || last <= first || strings.Contains(transcript, "不应提交") || strings.Contains(transcript, "private123") {
				t.Errorf("unexpected transcript: %q", transcript)
			}
			result = strings.Repeat("长", 151)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Content: result}}}})
	}))
	defer server.Close()
	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: server.URL, APIKey: "test", Model: "test"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GenerateConversationSummary(context.Background(), testAdmin, id)
	if err != nil || got != want || calls.Load() != 2 {
		t.Fatalf("Generate = %q, %v, calls %d", got, err, calls.Load())
	}
}

func TestConversationSummaryApplyDedicatedField(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	list, err := store.CreateListDef(model.ListDef{Name: "需求", AppToken: "base", TableID: "tbl", SummaryField: "处理结论", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{{Name: "处理结论", Type: 1}, {Name: "备注", Type: 1}}
	records := []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"备注": "原始内容"}}}
	if err := store.SaveListData(list.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	const convID = "conv-summary"
	if err := store.AddConversation(&model.Conversation{ID: convID, SourceListID: list.ID, SourceRecordID: "rec1"}); err != nil {
		t.Fatal(err)
	}
	writes := 0
	svc.listWriteFn = func(app, table, record string, values map[string]interface{}) error {
		writes++
		if app != "base" || table != "tbl" || record != "rec1" || len(values) != 1 || values["处理结论"] != "已验证" {
			t.Fatalf("unexpected write: %q %q %q %+v", app, table, record, values)
		}
		return nil
	}
	ctx := context.Background()
	if _, err := svc.ApplyConversationSummary(ctx, testAdmin, true, convID, SummaryTarget{RecordID: "unrelated"}, "已验证"); !errors.Is(err, ErrSummaryTarget) {
		t.Fatalf("unrelated target error = %v", err)
	}
	if _, err := svc.ApplyConversationSummary(ctx, testAdmin, true, convID, SummaryTarget{}, strings.Repeat("测", 151)); !errors.Is(err, ErrSummaryText) {
		t.Fatalf("long summary error = %v", err)
	}
	got, err := svc.ApplyConversationSummary(ctx, testAdmin, true, convID, SummaryTarget{}, " 已验证 ")
	if err != nil || got.ListID != list.ID || got.RecordID != "rec1" || writes != 1 {
		t.Fatalf("Apply = %+v, %v, writes %d", got, err, writes)
	}
	cached := store.GetListCache(list.ID).Records[0].Fields
	if cached["备注"] != "原始内容" || cached["处理结论"] != "已验证" {
		t.Fatalf("unexpected cache: %+v", cached)
	}
}

func TestAppendConversationSummaryPreservesText(t *testing.T) {
	segments := []interface{}{map[string]interface{}{"text": "原说明 "}, map[string]interface{}{"text": " 保留\n"}}
	previous := summaryCellText(segments)
	at := time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	got := appendSummaryText(previous, "已验证", at)
	want := "原说明  保留\n\n\n---\n【会话总结 2026-11-13】：已验证"
	if got != want || appendSummaryText(got, "已验证", at) != want {
		t.Fatalf("append = %q", got)
	}
}

func TestConversationSummaryAppendsLatestRemoteText(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	current := "飞书现有备注"
	var reads, writes int
	var mu sync.Mutex
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer summary-test-user" || r.URL.Path != "/open-apis/bitable/v1/apps/base/tables/tbl/records/rec1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			reads++
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"record": map[string]any{"record_id": "rec1", "fields": map[string]any{
					"备注": []map[string]string{{"text": current, "type": "text"}},
				}},
			}})
		case http.MethodPut:
			writes++
			var request struct{ Fields map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode update: %v", err)
			}
			current = request.Fields["备注"]
			_, _ = w.Write([]byte(`{"code":0}`))
		default:
			http.Error(w, "unexpected method", 405)
		}
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL = remote.URL
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: testAdmin.OpenID, AccessToken: "summary-test-user", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "需求", AppToken: "base", TableID: "tbl", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveListData(list.ID, []model.ListField{{Name: "备注", Type: 1}}, []model.ListRecord{
		{RecordID: "rec1", Fields: map[string]string{"备注": "旧缓存"}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.AddConversation(&model.Conversation{ID: "summary-append", SourceListID: list.ID, SourceRecordID: "rec1"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.ApplyConversationSummary(context.Background(), testAdmin, true, "summary-append", SummaryTarget{}, "已验收"); err != nil {
			t.Fatal(err)
		}
	}
	want := appendSummaryText("飞书现有备注", "已验收", time.Now())
	mu.Lock()
	defer mu.Unlock()
	if current != want || reads != 2 || writes != 1 || store.GetListCache(list.ID).Records[0].Fields["备注"] != want {
		t.Fatalf("result=%q reads=%d writes=%d", current, reads, writes)
	}
}
