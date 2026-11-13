package service

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestLists_SyncUsesFetcherAndKeepsDataOnError(t *testing.T) {
	svc, store := newMockService(t)
	var calls atomic.Int32
	fail := atomic.Bool{}
	release := make(chan struct{})
	svc.listFetchFn = func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error) {
		calls.Add(1)
		<-release
		if fail.Load() {
			return nil, nil, errors.New("无权限")
		}
		return []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"标题": "hello"}}}, nil
	}
	actor := Actor{OpenID: model.SeedAdminOpenID, Name: "admin"}
	d, err := svc.CreateList(actor, ListDefInput{Name: "需求", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o&view=vewabc"})
	if err != nil {
		t.Fatal(err)
	}
	if d.AppToken != "UDgwb8rnYaFc75sTsGTcRBKfnPb" || d.TableID != "tblQgr1L0PEBDs5o" || d.ViewID != "vewabc" || !d.AllowDispatch || d.Editable {
		t.Fatalf("解析/默认值不对: %+v", d)
	}
	// 创建时已触发一次；同步中再触发不并发
	if svc.TriggerListSync(d.ID, "") {
		t.Fatal("同一清单不应并发同步")
	}
	if _, syncing, _ := svc.ListData(d.ID); !syncing {
		t.Fatal("应显示同步中")
	}
	close(release)
	if !svc.WaitListSync(d.ID, 5*time.Second) {
		t.Fatal("等待超时")
	}
	c, _, _ := svc.ListData(d.ID)
	if len(c.Records) != 1 || c.LastError != "" || calls.Load() != 1 {
		t.Fatalf("同步结果不对: %+v calls=%d", c, calls.Load())
	}

	fail.Store(true)
	svc.TriggerListSync(d.ID, "")
	svc.WaitListSync(d.ID, 5*time.Second)
	c, _, _ = svc.ListData(d.ID)
	if c.LastError != "无权限" || len(c.Records) != 1 {
		t.Fatalf("失败应保留旧数据并记错误: %+v", c)
	}
	_ = store
}

func TestLists_LinkValidationAndMockFetch(t *testing.T) {
	svc, _ := newMockService(t)
	actor := Actor{OpenID: model.SeedAdminOpenID}
	if _, err := svc.CreateList(actor, ListDefInput{Name: "x", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb"}); err == nil {
		t.Fatal("缺 table 应报错")
	}
	if _, err := svc.CreateList(actor, ListDefInput{Name: "", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tbl1"}); err == nil {
		t.Fatal("空名称应报错")
	}
	if _, err := svc.CreateList(actor, ListDefInput{Name: "w", URL: "https://x.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd?table=tbl1"}); err == nil {
		t.Fatal("mock 下 wiki 链接应报错")
	}
	svc.wikiResolveFn = func(node, openID string) (string, error) { return "bascnResolved", nil }
	d, err := svc.CreateList(actor, ListDefInput{Name: "w", URL: "https://x.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd?table=tbl1"})
	if err != nil || d.AppToken != "bascnResolved" {
		t.Fatalf("wiki 解析: %v %+v", err, d)
	}
	// 真实拉取函数在 mock 下返回错误，记录到 last_error
	svc.WaitListSync(d.ID, 5*time.Second)
	c, _, _ := svc.ListData(d.ID)
	if c.LastError == "" {
		t.Fatal("mock 同步应记录错误")
	}
	f := false
	if _, err := svc.UpdateList(actor, d.ID, ListDefInput{Name: "w2", AllowDispatch: &f}); err != nil {
		t.Fatal(err)
	}
	if g := svc.GetListDef(d.ID); g.Name != "w2" || g.AllowDispatch || g.AppToken != "bascnResolved" {
		t.Fatalf("更新不对: %+v", g)
	}
	svc.WaitListSync(d.ID, 5*time.Second)
	if err := svc.DeleteList(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.ListData(d.ID); !errors.Is(err, ErrListNotFound) {
		t.Fatal("删除后应不存在")
	}
}

// 回归：HTTP 中间件已经持有 actorMu 时，用知识库链接新增清单不能在同一 goroutine 二次加锁。
// 2026-11-13 生产事故：CreateList → resolveListLink → WithActor 重入，把全局令牌锁永久锁死，
// 所有要走飞书接口的请求（含登录回调 CompleteLogin）一起挂住，表现为「授权成功后不跳转工作台」。
func TestLists_CreateListWithWikiLinkDoesNotDeadlockWhileActorLockHeld(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	svc.wikiResolveFn = nil // 走真实解析分支，即曾经重入加锁的那段
	cfg.Server.Mock = false // 脱离 mock 才会走到调飞书 get_node 的分支
	actor := Actor{OpenID: model.SeedAdminOpenID, Name: "admin"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.WithActor(actor.OpenID, func() {
			// 解析会请求飞书并失败，这里只关心「是否返回」，不关心返回什么
			_, _ = svc.CreateList(actor, ListDefInput{Name: "w", URL: "https://x.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd?table=tbl1"})
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("在已持有 actorMu 的情况下用知识库链接新增清单发生死锁")
	}
}
