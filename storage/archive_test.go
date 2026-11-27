package storage

import (
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestConvArchives_SetGetAndUnpin(t *testing.T) {
	store, dir := newSeededStore(t)
	convs := store.GetAllConversations()
	if len(convs) < 2 {
		t.Skip("种子数据会话不足")
	}
	a, b := convs[0].ID, convs[1].ID

	if err := store.SetConvArchive("ou_a", "conv_nope", true); err == nil {
		t.Fatal("不存在的会话应报错")
	}
	if err := store.SetConvPin("ou_a", a, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetConvArchive("ou_a", a, true); err != nil {
		t.Fatal(err)
	}
	got := store.GetConvArchives("ou_a")
	if got[a] == 0 {
		t.Fatal("应记录归档时间")
	}
	if _, pinned := store.GetConvPins("ou_a")[a]; pinned {
		t.Fatal("归档时应同步取消置顶")
	}
	t1 := got[a]
	if err := store.SetConvArchive("ou_a", a, true); err != nil {
		t.Fatal(err)
	}
	if store.GetConvArchives("ou_a")[a] != t1 {
		t.Fatal("重复归档应幂等且不改时间")
	}
	_ = store.SetConvArchive("ou_a", b, true)
	if len(store.GetConvArchives("ou_a")) != 2 || len(store.GetConvArchives("ou_b")) != 0 {
		t.Fatal("多人独立 / 多会话归档不对")
	}
	_ = store.SetConvArchive("ou_a", a, false)
	if _, ok := store.GetConvArchives("ou_a")[a]; ok {
		t.Fatal("取消归档失败")
	}

	again, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.GetConvArchives("ou_a")[b] == 0 {
		t.Fatal("归档未持久化")
	}
}

func TestUnarchiveOnMention(t *testing.T) {
	store, _ := newSeededStore(t)
	convs := store.GetAllConversations()
	if len(convs) < 1 {
		t.Skip("种子数据会话不足")
	}
	convID := convs[0].ID
	_, _ = store.UpsertWorkbenchUser("ou_alice", "爱丽丝", model.RoleMember)
	_, _ = store.UpsertWorkbenchUser("ou_bob", "鲍勃", model.RoleMember)
	_ = store.SetConvArchive("ou_alice", convID, true)
	_ = store.SetConvArchive("ou_bob", convID, true)

	// 自己发的消息不唤醒自己
	if woke := store.UnarchiveOnMention(convID, "ou_alice", "爱丽丝", "@爱丽丝 看下", []string{"ou_alice"}); len(woke) != 0 {
		t.Fatalf("自己 @ 自己不应唤醒: %v", woke)
	}
	if store.GetConvArchives("ou_alice")[convID] == 0 {
		t.Fatal("自己消息不应取消归档")
	}

	// 按 open_id 命中
	woke := store.UnarchiveOnMention(convID, "ou_sender", "路人", "hello", []string{"ou_alice", "all"})
	if len(woke) != 1 || woke[0] != "ou_alice" {
		t.Fatalf("应按 open_id 唤醒 alice: %v", woke)
	}
	if _, ok := store.GetConvArchives("ou_alice")[convID]; ok {
		t.Fatal("alice 应已取消归档")
	}
	if store.GetConvArchives("ou_bob")[convID] == 0 {
		t.Fatal("bob 未命中应仍归档")
	}

	// mention 为空时按 @姓名；不含 @所有人
	_ = store.SetConvArchive("ou_alice", convID, true)
	if woke = store.UnarchiveOnMention(convID, "ou_x", "X", "@所有人 集合", nil); len(woke) != 0 {
		t.Fatalf("@所有人不应唤醒: %v", woke)
	}
	if woke = store.UnarchiveOnMention(convID, "", "路人", "@鲍勃 请看", nil); len(woke) != 1 || woke[0] != "ou_bob" {
		t.Fatalf("senderOpenID 为空时仍应按姓名唤醒 bob: %v", woke)
	}
	// senderOpenID 为空但姓名能确认是本人发出 → 跳过
	_ = store.SetConvArchive("ou_alice", convID, true)
	if woke = store.UnarchiveOnMention(convID, "", "爱丽丝", "@爱丽丝 提醒", nil); len(woke) != 0 {
		t.Fatalf("空 senderOpenID 且姓名可确认本人时应跳过: %v", woke)
	}
	// senderOpenID 为空且无法确认本人 → 按 @姓名唤醒
	if woke = store.UnarchiveOnMention(convID, "", "路人甲", "@爱丽丝 提醒", nil); len(woke) != 1 || woke[0] != "ou_alice" {
		t.Fatalf("无法确认本人时应按姓名唤醒: %v", woke)
	}
}

func TestUnarchiveOnMention_NoNestedPersistRace(t *testing.T) {
	store, _ := newSeededStore(t)
	convs := store.GetAllConversations()
	convID := convs[0].ID
	_, _ = store.UpsertWorkbenchUser("ou_c", "陈晨", model.RoleMember)
	_ = store.SetConvArchive("ou_c", convID, true)
	start := time.Now()
	woke := store.UnarchiveOnMention(convID, "ou_other", "他人", "请 @陈晨 处理", nil)
	if len(woke) != 1 {
		t.Fatalf("应唤醒: %v", woke)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("归档唤醒异常慢，可能锁问题")
	}
}

func TestUnarchiveOnMention_TextBoundary(t *testing.T) {
	store, _ := newSeededStore(t)
	convs := store.GetAllConversations()
	if len(convs) < 1 {
		t.Skip("种子数据会话不足")
	}
	convID := convs[0].ID
	_, _ = store.UpsertWorkbenchUser("ou_zhang3", "张三", model.RoleMember)
	_, _ = store.UpsertWorkbenchUser("ou_zhang3f", "张三丰", model.RoleMember)
	_ = store.SetConvArchive("ou_zhang3", convID, true)
	_ = store.SetConvArchive("ou_zhang3f", convID, true)

	// @张三丰 不应误唤醒同前缀用户 张三
	woke := store.UnarchiveOnMention(convID, "ou_sender", "路人", "@张三丰 请看下这个问题", nil)
	if len(woke) != 1 || woke[0] != "ou_zhang3f" {
		t.Fatalf("woke=%v want [ou_zhang3f]", woke)
	}
	if store.GetConvArchives("ou_zhang3")[convID] == 0 {
		t.Fatal("张三不应被 @张三丰 误唤醒")
	}

	// 前面是 @张三丰，后面精确 @张三（接标点/空格）应唤醒张三
	woke2 := store.UnarchiveOnMention(convID, "ou_sender", "路人", "前面有人 @张三丰，现在找 @张三，请确认", nil)
	if len(woke2) != 1 || woke2[0] != "ou_zhang3" {
		t.Fatalf("woke2=%v want [ou_zhang3]", woke2)
	}
	if store.GetConvArchives("ou_zhang3")[convID] != 0 {
		t.Fatal("精确 @张三 应唤醒归档")
	}
}
