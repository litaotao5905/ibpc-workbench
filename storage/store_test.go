package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func newSeededStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	if err := store.SeedDemoDataIfEmpty(); err != nil {
		t.Fatalf("灌入种子数据失败: %v", err)
	}
	return store, dir
}

func containsConv(convs []*model.Conversation, id string) bool {
	for _, c := range convs {
		if c.ID == id {
			return true
		}
	}
	return false
}

// 读接口返回副本，修改返回值不影响内部数据
func TestStore_ReadsReturnCopies(t *testing.T) {
	store, _ := newSeededStore(t)

	conv := store.GetConversationByID("conv_001_1")
	if conv == nil {
		t.Fatalf("种子会话 conv_001_1 不存在")
	}
	conv.Title = "被外部篡改"
	conv.SourceItems = nil
	if again := store.GetConversationByID("conv_001_1"); again.Title == "被外部篡改" || !again.HasBinding() {
		t.Errorf("修改 GetConversationByID 返回值影响了内部数据")
	}

	msgs := store.GetMessagesByConversationID("conv_001_1")
	if len(msgs) == 0 {
		t.Fatalf("种子消息为空")
	}
	msgs[0].Content = "被外部篡改"
	if store.GetMessagesByConversationID("conv_001_1")[0].Content == "被外部篡改" {
		t.Errorf("修改 GetMessagesByConversationID 返回值影响了内部数据")
	}

	if err := store.SaveUserAuth(&model.FeishuUserAuth{AccessToken: "t1", Name: "张三"}); err != nil {
		t.Fatalf("保存授权失败: %v", err)
	}
	auth := store.GetUserAuth()
	auth.Name = "被外部篡改"
	if store.GetUserAuth().Name != "张三" {
		t.Errorf("修改 GetUserAuth 返回值影响了内部数据")
	}

	// UpdateConversationFn 是修改会话的正确方式
	if err := store.UpdateConversationFn("conv_001_1", func(c *model.Conversation) { c.Title = "新标题" }); err != nil {
		t.Fatalf("UpdateConversationFn 失败: %v", err)
	}
	if store.GetConversationByID("conv_001_1").Title != "新标题" {
		t.Errorf("UpdateConversationFn 未生效")
	}
}

func TestStore_MergeConversationMessagesKeepsLocal(t *testing.T) {
	store, _ := newSeededStore(t)
	convID := "conv_merge"
	if err := store.AddConversation(&model.Conversation{ID: convID, RootMessageID: "om_root", Status: "active"}); err != nil {
		t.Fatalf("添加会话失败: %v", err)
	}
	base := time.Now().Add(-time.Hour)
	local := []*model.Message{
		{ID: "local_user", ConversationID: convID, FeishuMsgID: "om_root", SenderType: "user", Content: "本地发起", CreatedAt: base},
		{ID: "local_sys", ConversationID: convID, SenderType: "system", Content: "系统通知", CreatedAt: base.Add(2 * time.Minute)},
		{ID: "local_fallback", ConversationID: convID, SenderType: "user", Content: "发送失败兜底", CreatedAt: base.Add(4 * time.Minute)},
	}
	for _, m := range local {
		if err := store.AddMessage(m); err != nil {
			t.Fatalf("添加本地消息失败: %v", err)
		}
	}

	remote := []*model.Message{
		{ID: "om_root", FeishuMsgID: "om_root", SenderType: "user", Content: "飞书根消息", CreatedAt: base},
		{ID: "om_reply1", FeishuMsgID: "om_reply1", SenderType: "bot", Content: "呆呆鸟回复", CreatedAt: base.Add(3 * time.Minute)},
	}
	merged, err := store.MergeConversationMessages(convID, remote)
	if err != nil {
		t.Fatalf("合并失败: %v", err)
	}
	if len(merged) != 4 {
		t.Fatalf("期望合并后 4 条消息，实际 %d 条", len(merged))
	}
	wantOrder := []string{"飞书根消息", "系统通知", "呆呆鸟回复", "发送失败兜底"}
	for i, w := range wantOrder {
		if merged[i].Content != w {
			t.Errorf("第 %d 条期望 %q，实际 %q", i, w, merged[i].Content)
		}
	}

	// 再次合并相同的远端消息不应产生重复
	merged2, err := store.MergeConversationMessages(convID, remote)
	if err != nil {
		t.Fatalf("二次合并失败: %v", err)
	}
	if len(merged2) != 4 {
		t.Errorf("重复合并产生了重复消息: %d 条", len(merged2))
	}
	if c := store.GetConversationByID(convID); c == nil || c.MessageCount != 4 {
		t.Errorf("合并后会话消息数未更新")
	}
}

func TestStore_CorruptFileIsBackedUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workbench_store.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("写入损坏文件失败: %v", err)
	}
	if _, err := NewStore(dir); err == nil {
		t.Fatalf("损坏的数据文件应返回错误")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录失败: %v", err)
	}
	backedUp := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "workbench_store.json.bak.") {
			backedUp = true
		}
	}
	if !backedUp {
		t.Errorf("损坏文件未备份为 .bak.<时间戳>")
	}
}

func TestStore_RemoteLatestAndHasNew(t *testing.T) {
	store, dir := newSeededStore(t)
	base := time.Now().Add(-time.Hour)
	if err := store.AddConversation(&model.Conversation{ID: "conv_n", RootMessageID: "om_root_n", ThreadID: "omt_n", Status: "active", LastMessageAt: base}); err != nil {
		t.Fatalf("添加会话失败: %v", err)
	}
	// 首次检查、从未拉过飞书消息：只记基线
	flagged, err := store.ApplyRemoteLatest([]RemoteLatest{{ConvID: "conv_n", MsgID: "om_1", At: base.Add(time.Minute)}})
	if err != nil || len(flagged) != 0 {
		t.Fatalf("首次检查不应标记: %v %v", flagged, err)
	}
	// 最新消息变化：标记，并把 LastMessageAt 推进到新消息时间
	at := base.Add(2 * time.Minute)
	flagged, err = store.ApplyRemoteLatest([]RemoteLatest{{ConvID: "conv_n", MsgID: "om_2", At: at}, {ConvID: "conv_missing", MsgID: "om_x"}})
	if err != nil || len(flagged) != 1 || flagged[0] != "conv_n" {
		t.Fatalf("应标记 conv_n: %v %v", flagged, err)
	}
	c := store.GetConversationByID("conv_n")
	if !c.HasNew || c.RemoteLatestMsgID != "om_2" || !c.LastMessageAt.Equal(at) {
		t.Fatalf("会话未正确更新: %+v", c)
	}
	// 读接口返回副本
	c.HasNew = false
	if !store.GetConversationByID("conv_n").HasNew {
		t.Fatalf("修改读取结果不应影响内部数据")
	}
	// 落盘后重启仍保留
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if !reloaded.GetConversationByID("conv_n").HasNew {
		t.Fatalf("has_new 未持久化")
	}
	// 清除标记
	if err := store.ClearConversationNew("conv_n"); err != nil {
		t.Fatalf("清除失败: %v", err)
	}
	if store.GetConversationByID("conv_n").HasNew {
		t.Fatalf("清除后仍为 has_new")
	}
	if err := store.ClearConversationNew("conv_missing"); err == nil {
		t.Fatalf("不存在的会话应返回错误")
	}
	// 拉全量合并后记录最新消息 ID，再检查同一 ID 不会重复标记
	if _, err := store.MergeConversationMessages("conv_n", []*model.Message{{ID: "om_3", FeishuMsgID: "om_3", CreatedAt: at.Add(time.Minute)}}); err != nil {
		t.Fatalf("合并失败: %v", err)
	}
	if c := store.GetConversationByID("conv_n"); c.RemoteLatestMsgID != "om_3" || c.HasNew {
		t.Fatalf("合并后应记录最新消息并清除标记: %+v", c)
	}
	flagged, _ = store.ApplyRemoteLatest([]RemoteLatest{{ConvID: "conv_n", MsgID: "om_3", At: at.Add(time.Minute)}})
	if len(flagged) != 0 || store.GetConversationByID("conv_n").HasNew {
		t.Fatalf("本地已有的最新消息不应标记")
	}
}

func TestMessageAndConversationWritesRollBack(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.UnixMilli(1700000000001).UTC()
	if err := store.AddConversation(&model.Conversation{ID: "existing", Title: "old", LastMessageAt: start}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{ID: "first", ConversationID: "existing", CreatedAt: start.Add(800 * time.Microsecond)}); err != nil {
		t.Fatal(err)
	}
	prev := store.GetConversationByID("existing")
	disk, err := os.ReadFile(store.filePath)
	if err != nil || bytes.Contains(disk, []byte("\n  ")) {
		t.Fatalf("persisted data should be compact: %v", err)
	}
	realPath := store.filePath
	store.filePath = filepath.Join(dir, "missing", "store.json")
	for _, id := range []string{"existing", "empty"} {
		if err := store.AddMessage(&model.Message{ID: "lost", ConversationID: id, CreatedAt: start.Add(time.Second)}); err == nil {
			t.Fatal("expected message write failure")
		}
	}
	if err := store.BatchConversations(func(batch *ConversationBatch) {
		batch.Get("existing").Title = "changed"
		batch.MarkChanged()
		batch.Add(&model.Conversation{ID: "new"})
	}); err == nil {
		t.Fatal("expected batch write failure")
	}
	if got := store.GetMessagesByConversationID("existing"); len(got) != 1 || got[0].ID != "first" || !got[0].CreatedAt.Equal(start) {
		t.Fatalf("messages after failed write: %+v", got)
	}
	if _, exists := store.data.Messages["empty"]; exists {
		t.Fatal("failed write created an empty message key")
	}
	got := store.GetConversationByID("existing")
	if got.MessageCount != prev.MessageCount || got.Title != prev.Title ||
		!got.LastMessageAt.Equal(prev.LastMessageAt) || !got.UpdatedAt.Equal(prev.UpdatedAt) ||
		store.GetConversationByID("new") != nil {
		t.Fatalf("conversation changed after failed write: %+v", got)
	}
	if stored, err := os.ReadFile(realPath); err != nil || !bytes.Equal(disk, stored) {
		t.Fatalf("persisted state changed after failed write: %v", err)
	}
}

// 种子数据（mock）：开发清单以通用清单缓存形式灌入，种子会话按清单条目绑定；重启后绑定保留，数据文件 0600
func TestStore_SeedDevListAndBindingSurvivesRestart(t *testing.T) {
	store, dir := newSeededStore(t)
	cache := store.GetListCache(model.DevListID)
	if len(cache.Records) != 4 || cache.Records[0].RecordID != "task_001" {
		t.Fatalf("种子开发清单 = %+v", cache.Records)
	}
	if got := store.GetConversationsBySource(model.DevListID, "task_001"); len(got) != 2 {
		t.Fatalf("task_001 会话 = %d", len(got))
	}
	conv := &model.Conversation{ID: "conv_x", Title: "自定义标题", RootMessageID: "om_x", Status: "active",
		SourceItems: []model.SourceItem{{ListID: model.DevListID, RecordID: "task_002"}, {ListID: "l1", RecordID: "r1"}}}
	if err := store.AddConversation(conv); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !containsConv(reloaded.GetConversationsBySource(model.DevListID, "task_002"), "conv_x") ||
		!containsConv(reloaded.GetConversationsBySource("l1", "r1"), "conv_x") {
		t.Fatal("重启后会话关联丢失")
	}
	if len(reloaded.GetListCache(model.DevListID).Records) != 4 {
		t.Fatal("重启后开发清单缓存丢失")
	}
	info, err := os.Stat(filepath.Join(dir, "workbench_store.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("数据文件权限应为 0600: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "workbench_store.json.bak-q48")); err == nil {
		t.Fatal("全新种子数据不需要迁移备份")
	}
}

func TestStore_NoSeedWithoutMock(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	if n := len(store.GetListCache(model.DevListID).Records); n != 0 {
		t.Errorf("非 mock 模式不应自动灌入种子数据，实际 %d 条", n)
	}
}

func TestStore_MergeConversationMessagesSkipsUnchangedWrite(t *testing.T) {
	store, dir := newSeededStore(t)
	const convID = "conv_unchanged"
	if err := store.AddConversation(&model.Conversation{ID: convID}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	remote := []*model.Message{
		{ID: "om_first", Content: "第一条", CreatedAt: at},
		{ID: "om_second", Content: "第二条", CreatedAt: at},
	}
	if _, err := store.MergeConversationMessages(convID, remote); err != nil {
		t.Fatal(err)
	}

	// 重新打开存储，覆盖 JSON 解码后时间位置可能不同的情况。
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(store.filePath, old, old); err != nil {
		t.Fatal(err)
	}
	remote[0].CreatedAt = at.In(time.FixedZone("UTC+8", 8*60*60))
	if _, err := store.MergeConversationMessages(convID, []*model.Message{remote[1], remote[0]}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.filePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("相同消息重写了磁盘文件: %v", info.ModTime())
	}

	remote[0].Content = "第一条已编辑"
	if _, err := store.MergeConversationMessages(convID, remote); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(store.filePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Equal(old) {
		t.Fatal("消息编辑后应写入磁盘")
	}
	if err := store.UpdateConversationFn(convID, func(c *model.Conversation) { c.HasNew = true }); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(store.filePath, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergeConversationMessages(convID, remote); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(store.filePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Equal(old) || store.GetConversationByID(convID).HasNew {
		t.Fatal("消息相同但未读标记变化时仍应写入磁盘")
	}
}
