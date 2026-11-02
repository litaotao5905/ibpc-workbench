package service

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func addRemoteConv(t *testing.T, store *storage.Store, id, root, thread string, last time.Time) {
	t.Helper()
	if err := store.AddConversation(&model.Conversation{
		ID: id, RootMessageID: root, ThreadID: thread, Status: "active", LastMessageAt: last, CreatedAt: last,
	}); err != nil {
		t.Fatalf("添加会话 %s 失败: %v", id, err)
	}
}

func convByID(t *testing.T, store *storage.Store, id string) *model.Conversation {
	t.Helper()
	c := store.GetConversationByID(id)
	if c == nil {
		t.Fatalf("会话 %s 不存在", id)
	}
	return c
}

func TestCheckNewMessages_FlagsOnlyRealNewMessages(t *testing.T) {
	svc, store := newMockService(t) // checkNewMessagesOnce 不看 mock 开关；取最新消息的函数由测试替换，不访问网络
	base := time.Now().Add(-time.Hour)

	// A：拉过全量（本地已有 om_a1）；B：从未打开过；C：当前打开的会话（刚拉过全量）；D：本地/mock 会话
	addRemoteConv(t, store, "conv_a", "om_root_a", "omt_a", base)
	addRemoteConv(t, store, "conv_b", "om_root_b", "omt_b", base.Add(time.Minute))
	addRemoteConv(t, store, "conv_c", "om_root_c", "omt_c", base.Add(2*time.Minute))
	addRemoteConv(t, store, "conv_d", "om_mock_root_d", "omt_d", base.Add(3*time.Minute))
	if _, err := store.MergeConversationMessages("conv_a", []*model.Message{
		{ID: "om_a1", FeishuMsgID: "om_a1", SenderType: "bot", Content: "旧回复", CreatedAt: base},
	}); err != nil {
		t.Fatalf("合并消息失败: %v", err)
	}
	svc.threadMu.Lock()
	svc.threadLastRun["conv_c"] = time.Now()
	svc.threadMu.Unlock()

	var mu sync.Mutex
	latest := map[string]string{"omt_a": "om_a2", "omt_b": "om_b1", "omt_c": "om_c9", "omt_d": "om_d9"}
	calls := map[string]int{}
	svc.fetchThreadLatest = func(threadID string) (string, time.Time, error) {
		mu.Lock()
		defer mu.Unlock()
		calls[threadID]++
		return latest[threadID], time.Now(), nil
	}

	if n := svc.checkNewMessagesOnce(); n != 1 {
		t.Fatalf("第一轮应只标记 conv_a，实际标记 %d 个", n)
	}
	if !convByID(t, store, "conv_a").HasNew {
		t.Errorf("conv_a 有本地没有的新消息，应标记 has_new")
	}
	if b := convByID(t, store, "conv_b"); b.HasNew || b.RemoteLatestMsgID != "om_b1" {
		t.Errorf("conv_b 首次检查只记基线不标记: has_new=%v latest=%q", b.HasNew, b.RemoteLatestMsgID)
	}
	mu.Lock()
	if calls["omt_c"] != 0 || calls["omt_d"] != 0 {
		t.Errorf("当前打开的会话与本地会话不应被检查: %v", calls)
	}
	mu.Unlock()

	// 有新消息的会话排在最前
	if all := store.GetAllConversations(); len(all) == 0 || all[0].ID != "conv_a" {
		t.Errorf("has_new 会话应排在最前")
	}

	// 第二轮：B 出现新消息 → 标记；A 最新消息未变 → 不重复计数
	mu.Lock()
	latest["omt_b"] = "om_b2"
	mu.Unlock()
	if n := svc.checkNewMessagesOnce(); n != 1 {
		t.Fatalf("第二轮应只新标记 conv_b，实际 %d 个", n)
	}
	if !convByID(t, store, "conv_b").HasNew {
		t.Errorf("conv_b 出现新消息后应标记 has_new")
	}

	// 打开会话（GET messages）清除标记；mock 配置下不访问飞书
	_, _ = svc.GetConversationMessages("conv_a", "")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && convByID(t, store, "conv_a").HasNew {
		time.Sleep(10 * time.Millisecond)
	}
	if convByID(t, store, "conv_a").HasNew {
		t.Errorf("打开会话后应清除 has_new")
	}

	// 本地已有该消息（例如刚拉过全量）不标记
	mu.Lock()
	latest["omt_a"] = "om_a1"
	mu.Unlock()
	svc.checkNewMessagesOnce()
	if convByID(t, store, "conv_a").HasNew {
		t.Errorf("本地已有的消息不应标记 has_new")
	}
}

func TestCheckNewMessages_AuthRequiredSilentlySkips(t *testing.T) {
	svc, store := newMockService(t) // checkNewMessagesOnce 不看 mock 开关；取最新消息的函数由测试替换，不访问网络
	addRemoteConv(t, store, "conv_a", "om_root_a", "omt_a", time.Now())
	var calls int32
	svc.fetchThreadLatest = func(string) (string, time.Time, error) {
		atomic.AddInt32(&calls, 1)
		return "", time.Time{}, fmt.Errorf("包装: %w", feishu.ErrUserAuthRequired)
	}
	if n := svc.checkNewMessagesOnce(); n != 0 {
		t.Fatalf("未授权时不应标记，实际 %d", n)
	}
	if c := convByID(t, store, "conv_a"); c.HasNew || c.RemoteLatestMsgID != "" {
		t.Errorf("未授权时不应修改会话: %+v", c)
	}
}

func TestTriggerNewMessageCheck_SingleFlightAndThrottle(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false // 单 goroutine 内设置，之后才触发检查
	addRemoteConv(t, store, "conv_a", "om_root_a", "omt_a", time.Now())

	var calls int32
	release := make(chan struct{})
	svc.fetchThreadLatest = func(string) (string, time.Time, error) {
		atomic.AddInt32(&calls, 1)
		<-release
		return "om_x", time.Now(), nil
	}

	svc.TriggerNewMessageCheck()
	svc.TriggerNewMessageCheck() // 正在执行：单飞，直接返回
	close(release)

	deadline := time.Now().Add(3 * time.Second)
	for {
		svc.newCheckMu.Lock()
		done := !svc.newCheckRunning && !svc.newCheckLastRun.IsZero()
		svc.newCheckMu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("后台检查未在 3 秒内结束")
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc.TriggerNewMessageCheck() // 30 秒节流期内：不再执行
	time.Sleep(50 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("单飞+节流下应只请求 1 次，实际 %d 次", n)
	}
}
