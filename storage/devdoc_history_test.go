package storage

import (
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestLatestDevDocFromConversations(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	store.data.Conversations["c1"] = &model.Conversation{ID: "c1", CreatorID: "ou_a", DocURL: "https://x/docx/old", CreatedAt: now.Add(-3 * time.Hour)}
	store.data.Conversations["c2"] = &model.Conversation{ID: "c2", CreatorID: "ou_a", DocURL: "https://x/docx/new", CreatedAt: now.Add(-1 * time.Hour)}
	store.data.Conversations["c3"] = &model.Conversation{ID: "c3", CreatorID: "ou_b", DocURL: "https://x/docx/other", CreatedAt: now}
	store.data.Conversations["c4"] = &model.Conversation{ID: "c4", CreatorID: "ou_a", CreatedAt: now} // 没带文档

	if u, _, ok := store.LatestDevDocFromConversations("ou_a"); !ok || u != "https://x/docx/new" {
		t.Fatalf("want latest own doc, got %q %v", u, ok)
	}
	if u, _, ok := store.LatestDevDocFromConversations("ou_b"); !ok || u != "https://x/docx/other" {
		t.Fatalf("each user sees only own: %q %v", u, ok)
	}
	if _, _, ok := store.LatestDevDocFromConversations("ou_none"); ok {
		t.Fatal("unknown user must see nothing")
	}
	// 作废之后：此前会话里的文档链接不再展示；之后新发起的会话重新生效
	if err := store.MarkDevDocRevoked("ou_a"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := store.LatestDevDocFromConversations("ou_a"); ok {
		t.Fatal("revoked docs must not be shown")
	}
	store.data.Conversations["c5"] = &model.Conversation{ID: "c5", CreatorID: "ou_a", DocURL: "https://x/docx/fresh", CreatedAt: time.Now().Add(time.Second)}
	if u, _, ok := store.LatestDevDocFromConversations("ou_a"); !ok || u != "https://x/docx/fresh" {
		t.Fatalf("after revoke, new doc shows: %q %v", u, ok)
	}
}
