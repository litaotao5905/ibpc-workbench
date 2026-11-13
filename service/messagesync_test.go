package service

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func waitThreadIdle(t *testing.T, svc *WorkbenchService, convID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		svc.threadMu.Lock()
		running := svc.threadRunning[convID]
		svc.threadMu.Unlock()
		if !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("会话 %s 的消息同步未在 3 秒内结束", convID)
}

func TestGetConversationMessages_ReturnsCacheThenIncremental(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false

	base := time.Unix(1_700_000_001, 0)
	addRemoteConv(t, store, "conv_a", "om_1", "omt_a", base)
	if _, err := store.MergeConversationMessages("conv_a", []*model.Message{
		{ID: "om_1", FeishuMsgID: "om_1", Content: "旧内容", CreatedAt: base},
	}); err != nil {
		t.Fatalf("准备本地消息失败: %v", err)
	}

	release := make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		unlock()
		waitThreadIdle(t, svc, "conv_a")
	})

	var incCalls int32
	var fullCalls int32
	svc.fetchThreadMessages = func(string, string) ([]*model.Message, error) {
		atomic.AddInt32(&fullCalls, 1)
		t.Errorf("已有游标时不应全量拉取")
		return nil, nil
	}
	svc.fetchThreadIncremental = func(threadID, rootID string, since time.Time, includeRoot bool) ([]*model.Message, error) {
		atomic.AddInt32(&incCalls, 1)
		if threadID != "omt_a" || rootID != "om_1" || includeRoot {
			t.Errorf("增量参数异常: thread=%s root=%s includeRoot=%v", threadID, rootID, includeRoot)
		}
		if !since.Equal(base.Add(-2 * time.Minute)) {
			t.Errorf("增量起点应向前覆盖两分钟，got %v", since)
		}
		<-release
		return []*model.Message{
			{ID: "om_1", FeishuMsgID: "om_1", Content: "新内容", CreatedAt: base},
			{ID: "om_2", FeishuMsgID: "om_2", Content: "新回复", CreatedAt: base.Add(time.Minute)},
		}, nil
	}

	done := make(chan struct{})
	var msgs []*model.Message
	var syncing bool
	go func() {
		msgs, syncing = svc.GetConversationMessages("conv_a", "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("有缓存时 GetConversationMessages 不应等待飞书")
	}
	if !syncing {
		t.Fatal("应在后台发起增量同步")
	}
	if len(msgs) != 1 || msgs[0].Content != "旧内容" {
		t.Fatalf("应立刻返回本地缓存，got %+v", msgs)
	}
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&incCalls) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("增量同步没有开始")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 同步进行中再次打开：仍立刻返回缓存，且不再发起第二次飞书请求
	msgs2, syncing2 := svc.GetConversationMessages("conv_a", "")
	if syncing2 || len(msgs2) != 1 {
		t.Fatalf("同步进行中应直接返回缓存: syncing=%v n=%d", syncing2, len(msgs2))
	}
	if atomic.LoadInt32(&incCalls) != 1 || atomic.LoadInt32(&fullCalls) != 0 {
		t.Fatalf("飞书请求次数异常 inc=%d full=%d", incCalls, fullCalls)
	}

	unlock()
	waitThreadIdle(t, svc, "conv_a")

	got := store.GetMessagesByConversationID("conv_a")
	if len(got) != 2 {
		t.Fatalf("合并后应去重为 2 条，实际 %d: %+v", len(got), got)
	}
	if got[0].FeishuMsgID != "om_1" || got[0].Content != "新内容" || got[1].FeishuMsgID != "om_2" {
		t.Fatalf("应按消息 ID 去重并用远端内容覆盖编辑: %+v", got)
	}

	// 节流窗口内不再打飞书，但能读到刚合并的结果
	msgs3, syncing3 := svc.GetConversationMessages("conv_a", "")
	if syncing3 || len(msgs3) != 2 || msgs3[1].Content != "新回复" {
		t.Fatalf("节流内应返回已合并的本地消息: syncing=%v %+v", syncing3, msgs3)
	}
	if atomic.LoadInt32(&incCalls) != 1 {
		t.Fatalf("节流内不应再次增量拉取，inc=%d", incCalls)
	}
}

func TestGetConversationMessages_ColdCacheFullSyncInBackground(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false

	base := time.Unix(1_700_000_000, 0)
	addRemoteConv(t, store, "conv_cold", "om_root", "omt_cold", base)

	var incCalls int32
	var fullCalls int32
	svc.fetchThreadIncremental = func(string, string, time.Time, bool) ([]*model.Message, error) {
		atomic.AddInt32(&incCalls, 1)
		t.Errorf("没有游标时不应走增量")
		return nil, nil
	}
	svc.fetchThreadMessages = func(threadID, rootID string) ([]*model.Message, error) {
		atomic.AddInt32(&fullCalls, 1)
		if threadID != "omt_cold" || rootID != "om_root" {
			t.Errorf("全量参数异常: %s %s", threadID, rootID)
		}
		return []*model.Message{
			{ID: "om_root", FeishuMsgID: "om_root", Content: "根", CreatedAt: base},
			{ID: "om_2", FeishuMsgID: "om_2", Content: "回复", CreatedAt: base.Add(time.Minute)},
		}, nil
	}

	msgs, syncing := svc.GetConversationMessages("conv_cold", "")
	if !syncing || len(msgs) != 0 {
		t.Fatalf("冷缓存应立刻返回空列表并在后台补全量: syncing=%v n=%d", syncing, len(msgs))
	}
	waitThreadIdle(t, svc, "conv_cold")
	if atomic.LoadInt32(&fullCalls) != 1 || atomic.LoadInt32(&incCalls) != 0 {
		t.Fatalf("冷缓存应只全量一次，full=%d inc=%d", fullCalls, incCalls)
	}
	got := store.GetMessagesByConversationID("conv_cold")
	if len(got) != 2 || store.GetConversationByID("conv_cold").RemoteLatestMsgID != "om_2" {
		t.Fatalf("全量结果应落盘并记下游标: %+v conv=%+v", got, store.GetConversationByID("conv_cold"))
	}

	// 有了游标之后改为增量
	svc.fetchThreadIncremental = func(threadID, rootID string, since time.Time, includeRoot bool) ([]*model.Message, error) {
		atomic.AddInt32(&incCalls, 1)
		if includeRoot {
			t.Errorf("根消息已在本地，不应再拉根消息")
		}
		return []*model.Message{
			{ID: "om_3", FeishuMsgID: "om_3", Content: "更新", CreatedAt: base.Add(2 * time.Minute)},
		}, nil
	}
	// 避开 4 秒节流
	svc.threadMu.Lock()
	svc.threadLastRun["conv_cold"] = time.Now().Add(-time.Minute)
	svc.threadMu.Unlock()

	if _, syncing := svc.GetConversationMessages("conv_cold", ""); !syncing {
		t.Fatal("有游标后应走增量同步")
	}
	waitThreadIdle(t, svc, "conv_cold")
	if atomic.LoadInt32(&fullCalls) != 1 || atomic.LoadInt32(&incCalls) != 1 {
		t.Fatalf("第二次应为增量，full=%d inc=%d", fullCalls, incCalls)
	}
	if n := len(store.GetMessagesByConversationID("conv_cold")); n != 3 {
		t.Fatalf("增量应在全量结果上追加，实际 %d 条", n)
	}
}

func TestGetConversationMessages_MockAndLocalRootDoNotSync(t *testing.T) {
	svc, store := newMockService(t)
	base := time.Now().Add(-time.Hour)
	addRemoteConv(t, store, "conv_a", "om_root_a", "omt_a", base)
	if _, err := store.MergeConversationMessages("conv_a", []*model.Message{
		{ID: "om_a1", FeishuMsgID: "om_a1", Content: "本地", CreatedAt: base},
	}); err != nil {
		t.Fatalf("合并失败: %v", err)
	}
	if err := store.UpdateConversationFn("conv_a", func(c *model.Conversation) { c.HasNew = true }); err != nil {
		t.Fatalf("标记新消息失败: %v", err)
	}

	var calls int32
	svc.fetchThreadMessages = func(string, string) ([]*model.Message, error) {
		atomic.AddInt32(&calls, 1)
		return nil, nil
	}
	svc.fetchThreadIncremental = func(string, string, time.Time, bool) ([]*model.Message, error) {
		atomic.AddInt32(&calls, 1)
		return nil, nil
	}

	msgs, syncing := svc.GetConversationMessages("conv_a", "")
	if syncing || len(msgs) != 1 || msgs[0].Content != "本地" {
		t.Fatalf("mock 应只返回本地消息: syncing=%v %+v", syncing, msgs)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && store.GetConversationByID("conv_a").HasNew {
		time.Sleep(10 * time.Millisecond)
	}
	if store.GetConversationByID("conv_a").HasNew {
		t.Fatal("打开会话应清除 has_new")
	}

	addRemoteConv(t, store, "conv_local", "om_mock_root", "omt_local", base)
	svc2, store2, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	addRemoteConv(t, store2, "conv_local", "om_mock_root", "omt_local", base)
	svc2.fetchThreadMessages = svc.fetchThreadMessages
	svc2.fetchThreadIncremental = svc.fetchThreadIncremental
	if _, syncing := svc2.GetConversationMessages("conv_local", ""); syncing {
		t.Fatal("非飞书话题不应同步")
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatalf("mock 与本地话题都不应访问飞书，calls=%d", calls)
	}
}

func TestConversationUnavailableIsScopedToReader(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	addRemoteConv(t, store, "conv_deleted", "om_deleted", "omt_deleted", time.Now())
	svc.fetchThreadMessages = func(string, string) ([]*model.Message, error) {
		return nil, feishu.ErrThreadDeleted
	}
	_, syncing := svc.GetConversationMessages("conv_deleted", "reader-a")
	if !syncing {
		t.Fatal("expected remote read")
	}
	waitThreadIdle(t, svc, "conv_deleted")
	if !svc.ConversationUnavailable("conv_deleted", "reader-a") || svc.ConversationUnavailable("conv_deleted", "reader-b") {
		t.Fatal("deletion marker must apply to the reader who observed it")
	}
}
