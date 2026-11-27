package service

import (
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestSetConversationArchiveAndApply(t *testing.T) {
	svc, store := newMockService(t)
	_ = store.SeedDemoDataIfEmpty()
	convs := store.GetAllConversations()
	if len(convs) == 0 {
		t.Fatal("需要种子会话")
	}
	convID := convs[0].ID
	actor := Actor{OpenID: "ou_archiver", Name: "归档人"}

	if err := svc.SetConversationPin(actor, convID, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetConversationArchive(actor, convID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.GetConversationPins(actor)[convID]; ok {
		t.Fatal("归档应取消置顶")
	}
	views := store.GetAllConversations()
	svc.ApplyConversationArchives(actor, views)
	found := false
	for _, c := range views {
		if c.ID == convID {
			found = true
			if !c.Archived || c.ArchivedAt == 0 {
				t.Fatalf("视图字段未填充: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("会话丢失")
	}
	other := Actor{OpenID: "ou_other"}
	svc.ApplyConversationArchives(other, views)
	for _, c := range views {
		if c.ID == convID && c.Archived {
			t.Fatal("他人不应看到归档标记")
		}
	}
}

func TestMergeRemoteMessages_UnarchivesOnMention(t *testing.T) {
	svc, store := newMockService(t)
	_ = store.SeedDemoDataIfEmpty()
	convs := store.GetAllConversations()
	conv := convs[0]
	_, _ = store.UpsertWorkbenchUser("ou_wake", "唤醒者", model.RoleMember)
	_ = store.SetConvArchive("ou_wake", conv.ID, true)

	msg := &model.Message{
		ID: "om_new_wake", FeishuMsgID: "om_new_wake",
		SenderID: "ou_other", SenderName: "他人", SenderType: "user",
		Content: "@唤醒者 请看", MentionOpenIDs: []string{"ou_wake"},
		CreatedAt: time.Now(),
	}
	svc.mergeRemoteMessages(conv, []*model.Message{msg}, true)
	if _, ok := store.GetConvArchives("ou_wake")[conv.ID]; ok {
		t.Fatal("新消息 @ 本人应取消归档")
	}
}
