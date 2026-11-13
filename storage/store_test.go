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

func TestStore_TaskAndConversations(t *testing.T) {
	store, tempDir := newSeededStore(t)

	// 验证初始种子数据
	tasks := store.GetTasks("", "")
	if len(tasks) == 0 {
		t.Fatalf("期望有初始种子任务，但获取为空")
	}
	// 结果按 ID 稳定排序，不依赖 map 遍历顺序
	for i := 1; i < len(tasks); i++ {
		if tasks[i-1].ID > tasks[i].ID {
			t.Fatalf("GetTasks 结果未按 ID 排序")
		}
	}

	// 固定使用种子任务 task_003（状态为 pending），不依赖 tasks[0]
	targetTask := store.GetTaskByID("task_003")
	if targetTask == nil {
		t.Fatalf("种子任务 task_003 不存在")
	}
	updatedTask, err := store.UpdateTaskStatus(targetTask.ID, model.StatusDone)
	if err != nil {
		t.Fatalf("更新任务状态失败: %v", err)
	}
	if updatedTask.Status != model.StatusDone {
		t.Errorf("期望状态为 done，实际为 %s", updatedTask.Status)
	}

	// 测试一个任务关联多个会话
	newConv := &model.Conversation{
		ID:            "conv_test_multi_1",
		TaskID:        targetTask.ID,
		TaskCode:      targetTask.Code,
		Title:         "多会话测试分支-1",
		RootMessageID: "om_test_root_1",
		Status:        "active",
		CreatedAt:     time.Now(),
	}
	if err := store.AddConversation(newConv); err != nil {
		t.Fatalf("添加新会话失败: %v", err)
	}

	if !containsConv(store.GetConversationsByTaskID(targetTask.ID), newConv.ID) {
		t.Errorf("未在任务关联会话列表中找到新建的会话")
	}

	// 消息添加
	msg := &model.Message{
		ID:             "msg_test_01",
		ConversationID: newConv.ID,
		TaskCode:       targetTask.Code,
		SenderType:     "user",
		SenderName:     "李涛涛",
		Content:        "测试消息发送",
	}
	if err := store.AddMessage(msg); err != nil {
		t.Fatalf("添加消息失败: %v", err)
	}

	msgs := store.GetMessagesByConversationID(newConv.ID)
	if len(msgs) != 1 || msgs[0].Content != "测试消息发送" {
		t.Errorf("读取会话消息异常，期望 1 条消息，实际 %d 条", len(msgs))
	}

	// 测试持久化重载
	storeReloaded, err := NewStore(tempDir)
	if err != nil {
		t.Fatalf("重载 Store 失败: %v", err)
	}
	taskReloaded := storeReloaded.GetTaskByID(targetTask.ID)
	if taskReloaded == nil || taskReloaded.Status != model.StatusDone {
		t.Errorf("持久化重载后任务状态不符合预期")
	}
	msgsReloaded := storeReloaded.GetMessagesByConversationID(newConv.ID)
	if len(msgsReloaded) != 1 {
		t.Errorf("持久化重载后消息数量不符合预期")
	}

	info, err := os.Stat(filepath.Join(tempDir, "workbench_store.json"))
	if err != nil {
		t.Fatalf("数据文件不存在: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("数据文件权限应为 0600，实际 %v", info.Mode().Perm())
	}
}

func containsConv(convs []*model.Conversation, id string) bool {
	for _, c := range convs {
		if c.ID == id {
			return true
		}
	}
	return false
}

// 会话有消息且标题/消息都不含开发编号时，仍按显式绑定归属任务；重启后归属保留
func TestStore_ConversationBindingSurvivesRestart(t *testing.T) {
	store, dir := newSeededStore(t)
	task := store.GetTaskByID("task_002")
	if task == nil {
		t.Fatalf("种子任务 task_002 不存在")
	}

	conv := &model.Conversation{
		ID:            "conv_custom_title",
		TaskID:        task.ID,
		TaskCode:      task.Code,
		Title:         "自定义标题（不含编号）",
		RootMessageID: "om_test_custom",
		Status:        "active",
	}
	if err := store.AddConversation(conv); err != nil {
		t.Fatalf("添加会话失败: %v", err)
	}
	if err := store.AddMessage(&model.Message{
		ID:             "msg_no_code",
		ConversationID: conv.ID,
		SenderType:     "user",
		Content:        "这条消息不包含任何开发编号",
	}); err != nil {
		t.Fatalf("添加消息失败: %v", err)
	}

	if !containsConv(store.GetConversationsByTask(task.ID, task.Code), conv.ID) {
		t.Fatalf("消息不含编号的会话未归属到任务")
	}
	if got := store.GetTaskByID(task.ID).ConversationCount; got < 1 {
		t.Errorf("任务会话数统计异常: %d", got)
	}

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("重载 Store 失败: %v", err)
	}
	if !containsConv(reloaded.GetConversationsByTask(task.ID, ""), conv.ID) {
		t.Fatalf("重启后会话归属丢失")
	}
	c := reloaded.GetConversationByID(conv.ID)
	if c == nil || c.TaskID != task.ID || c.TaskCode != task.Code {
		t.Errorf("重启后会话 task_id/task_code 被清空: %+v", c)
	}
}

// 读接口返回副本，修改返回值不影响内部数据
func TestStore_ReadsReturnCopies(t *testing.T) {
	store, _ := newSeededStore(t)

	task := store.GetTaskByID("task_001")
	if task == nil {
		t.Fatalf("种子任务 task_001 不存在")
	}
	task.Title = "被外部篡改"
	task.Fields["状态"] = "被外部篡改"
	if again := store.GetTaskByID("task_001"); again.Title == "被外部篡改" || again.Fields["状态"] == "被外部篡改" {
		t.Errorf("修改 GetTaskByID 返回值影响了内部数据")
	}

	for _, tk := range store.GetTasks("", "") {
		tk.Status = model.StatusBlocked
	}
	if store.GetTaskByID("task_001").Status == model.StatusBlocked {
		t.Errorf("修改 GetTasks 返回值影响了内部数据")
	}

	conv := store.GetConversationByID("conv_001_1")
	if conv == nil {
		t.Fatalf("种子会话 conv_001_1 不存在")
	}
	conv.Title = "被外部篡改"
	conv.TaskID = ""
	if again := store.GetConversationByID("conv_001_1"); again.Title == "被外部篡改" || again.TaskID == "" {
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

func TestStore_UpdateTaskStatusUsesConfiguredColumn(t *testing.T) {
	store, _ := newSeededStore(t)
	task, err := store.UpdateTaskStatusWithField("task_001", model.StatusReview, "开发状态")
	if err != nil {
		t.Fatalf("更新状态失败: %v", err)
	}
	if task.Fields["开发状态"] != "联调中" {
		t.Errorf("未写入配置的状态列: %v", task.Fields["开发状态"])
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

func TestStore_NoSeedWithoutMock(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	if n := len(store.GetAllTasks()); n != 0 {
		t.Errorf("非 mock 模式不应自动灌入种子数据，实际 %d 条", n)
	}
}

func TestStore_UpdateTaskStatusOption(t *testing.T) {
	store, _ := newSeededStore(t)
	task, err := store.UpdateTaskStatusOption("task_003", "开发状态", "进行中 40%", model.StatusInProgress, 40)
	if err != nil {
		t.Fatalf("按选项更新状态失败: %v", err)
	}
	if task.Fields["开发状态"] != "进行中 40%" || task.Status != model.StatusInProgress || task.Progress != 40 {
		t.Errorf("更新结果异常: status=%s progress=%d field=%v", task.Status, task.Progress, task.Fields["开发状态"])
	}
	// progress<0 时不改进度
	task, err = store.UpdateTaskStatusOption("task_003", "开发状态", "已延迟", model.StatusBlocked, -1)
	if err != nil {
		t.Fatalf("按选项更新状态失败: %v", err)
	}
	if task.Progress != 40 || task.Fields["开发状态"] != "已延迟" {
		t.Errorf("progress<0 不应修改进度: %+v", task)
	}
	if _, err := store.UpdateTaskStatusOption("task_not_exist", "开发状态", "未开始", model.StatusPending, 0); err == nil {
		t.Errorf("不存在的任务应返回错误")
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

func TestTaskReplacementRollsBackBindingMigration(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceTasks([]*model.Task{{ID: "old", Title: "same title", BitableRecordID: "rec_old"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddConversation(&model.Conversation{ID: "conv", TaskIDs: []string{"old"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddWorkspaceLink("ou_test", "task:old", model.WorkspaceLink{Source: "drive", Token: "example"}); err != nil {
		t.Fatal(err)
	}
	s.filePath = filepath.Join(t.TempDir(), "missing", "store.json")
	if err := s.ReplaceTasks([]*model.Task{{ID: "new", Title: "same title", BitableRecordID: "rec_new"}}); err == nil {
		t.Fatal("expected write failure")
	}
	conv := s.GetConversationByID("conv")
	if s.GetTaskByID("old") == nil || s.GetTaskByID("new") != nil || len(conv.TaskIDs) != 1 || conv.TaskIDs[0] != "old" ||
		len(s.GetWorkspaceLinks("ou_test", "task:old")) != 1 || len(s.GetWorkspaceLinks("ou_test", "task:new")) != 0 || s.data.TaskNumbers["rec_new"] != 0 {
		t.Fatalf("failed task replacement changed state: %+v", conv)
	}
}
