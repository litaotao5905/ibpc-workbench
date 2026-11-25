package service

import (
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestSearchConversationMessages_ANDMatchSnippetAndOrder(t *testing.T) {
	svc, store := newMockService(t)
	c1 := &model.Conversation{ID: "conv_search_1", ChatID: "oc_mock", Title: "接口联调"}
	c2 := &model.Conversation{ID: "conv_search_2", ChatID: "oc_mock", Title: "页面样式"}
	if err := store.AddConversation(c1); err != nil {
		t.Fatal(err)
	}
	if err := store.AddConversation(c2); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-10 * time.Minute)
	longPrefix := strings.Repeat("前置无关背景信息说明", 6)
	longSuffix := strings.Repeat("后续收尾补充日志信息", 6)
	if err := store.AddMessage(&model.Message{
		ID: "m1", ConversationID: c1.ID, SenderName: "张三",
		Content:   "这里只提到了 Bitable 超时",
		CreatedAt: t0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{
		ID: "m2", ConversationID: c1.ID, SenderName: "李四",
		Content:   longPrefix + "飞书 Bitable 同步出现 1254607 错误需要退避重试" + longSuffix,
		CreatedAt: t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{
		ID: "m3", ConversationID: c2.ID, SenderName: "王五",
		Content:   "只包含 bitable 关键字，没有那个错误码",
		CreatedAt: t0.Add(5 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	// Empty query returns no hits.
	if got := svc.SearchConversationMessages([]*model.Conversation{c1, c2}, "   "); len(got) != 0 {
		t.Fatalf("empty query should return 0 hits, got %+v", got)
	}

	// Multi-token AND query (case-insensitive) matches only c1's m2 (c2 lacks "1254607").
	hits := svc.SearchConversationMessages([]*model.Conversation{c1, c2}, "BITABLE 1254607")
	if len(hits) != 1 || hits[0].ConversationID != c1.ID || hits[0].MatchCount != 1 {
		t.Fatalf("unexpected search hits: %+v", hits)
	}
	if !strings.Contains(hits[0].Snippet, "1254607") || !strings.Contains(hits[0].Snippet, "…") {
		t.Fatalf("expected truncated snippet centered around hit, got %q", hits[0].Snippet)
	}

	// Single token "bitable" matches both c1 (2 msgs, newest m2) and c2 (1 msg), ordered newest match first.
	hits2 := svc.SearchConversationMessages([]*model.Conversation{c1, c2}, "bitable")
	if len(hits2) != 2 || hits2[0].ConversationID != c2.ID || hits2[1].ConversationID != c1.ID || hits2[1].MatchCount != 2 {
		t.Fatalf("unexpected multi-hit result: %+v", hits2)
	}
}
