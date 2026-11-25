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

func TestLists_UpdateListRecordWritesEditableFieldsOnly(t *testing.T) {
	svc, store := newMockService(t)
	def, err := store.CreateListDef(model.ListDef{Name: "问题清单", AppToken: "bascnX", TableID: "tblX", Editable: true, TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "标题", Type: 1, Primary: true},
		{Name: "工时", Type: 2},
		{Name: "状态", Type: 3, Options: []string{"待处理", "已处理"}},
		{Name: "日期", Type: 5},
		{Name: "标签", Type: 4, Options: []string{"甲", "乙"}},
		{Name: "创建时间", Type: 1001, ReadOnly: true},
	}
	records := []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"标题": "旧标题", "状态": "待处理"}}}
	if err := store.SaveListData(def.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	var gotApp, gotTbl, gotRec string
	var gotFields map[string]interface{}
	svc.listWriteFn = func(appToken, tableID, recordID string, f map[string]interface{}) error {
		gotApp, gotTbl, gotRec, gotFields = appToken, tableID, recordID, f
		return nil
	}
	rec, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"标题": "新标题", "工时": "3.5", "状态": "已处理", "日期": "2026-11-13"})
	if err != nil {
		t.Fatal(err)
	}
	if gotApp != "bascnX" || gotTbl != "tblX" || gotRec != "rec1" {
		t.Fatalf("回写目标不对: %s %s %s", gotApp, gotTbl, gotRec)
	}
	if len(gotFields) != 4 || gotFields["标题"] != "新标题" || gotFields["工时"] != 3.5 || gotFields["状态"] != "已处理" {
		t.Fatalf("回写内容不对: %+v", gotFields)
	}
	if _, ok := gotFields["日期"].(int64); !ok {
		t.Fatalf("日期应转毫秒时间戳: %#v", gotFields["日期"])
	}
	if rec.Fields["标题"] != "新标题" || rec.Fields["工时"] != "3.5" || rec.Fields["日期"] != "2026-11-13" {
		t.Fatalf("返回记录不对: %+v", rec.Fields)
	}
	if c := store.GetListCache(def.ID); c.Records[0].Fields["标题"] != "新标题" || c.Records[0].Fields["日期"] != "2026-11-13" {
		t.Fatalf("本地缓存没更新: %+v", c.Records[0].Fields)
	}
	// 只读 / 不支持的字段类型拒绝
	if _, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"创建时间": "2026-11-13"}); err == nil {
		t.Fatal("只读字段应拒绝")
	}
	if _, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"标签": "甲"}); err == nil {
		t.Fatal("多选字段应拒绝")
	}
	// 选项不存在时不新增选项
	if _, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"状态": "不存在的选项"}); err == nil {
		t.Fatal("非法选项应拒绝")
	}
	// 写入失败时本地缓存不能改
	svc.listWriteFn = func(appToken, tableID, recordID string, f map[string]interface{}) error {
		return errors.New("无权限")
	}
	if _, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"标题": "失败标题"}); err == nil {
		t.Fatal("写入失败应报错")
	}
	if c := store.GetListCache(def.ID); c.Records[0].Fields["标题"] != "新标题" {
		t.Fatalf("写入失败不应改本地缓存: %+v", c.Records[0].Fields)
	}
}

func TestLists_UpdateListRecordRejectsWhenEditableOff(t *testing.T) {
	svc, store := newMockService(t)
	def, err := store.CreateListDef(model.ListDef{Name: "只读清单", AppToken: "bascnX", TableID: "tblX"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveListData(def.ID, []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{{RecordID: "rec1"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	called := false
	svc.listWriteFn = func(appToken, tableID, recordID string, f map[string]interface{}) error {
		called = true
		return nil
	}
	if _, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"标题": "x"}); !errors.Is(err, ErrListNotEditable) {
		t.Fatalf("应返回 ErrListNotEditable，实际 %v", err)
	}
	if called {
		t.Fatal("未开启编辑时不应写回")
	}
}

func TestStoreTouchListSyncedAndLastModifiedPreserved(t *testing.T) {
	svc, store := newMockService(t)
	_ = svc
	d, err := store.CreateListDef(model.ListDef{Name: "测试", AppToken: "app1", TableID: "tbl1"})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-2 * time.Minute)
	if err := store.SaveListSyncResult(d.ID, 42, []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{
		{RecordID: "rec1", LastModifiedTime: 1794581875000, Fields: map[string]string{"标题": "A"}},
	}, t0); err != nil {
		t.Fatal(err)
	}
	c := store.GetListCache(d.ID)
	if c.Revision != 42 || len(c.Records) != 1 || c.Records[0].LastModifiedTime != 1794581875000 {
		t.Fatalf("SaveListSyncResult 丢字段: %+v", c)
	}
	t1 := time.Now()
	if err := store.TouchListSynced(d.ID, 42, t1); err != nil {
		t.Fatal(err)
	}
	c = store.GetListCache(d.ID)
	if !c.LastSyncedAt.Equal(t1) || c.Revision != 42 {
		t.Fatalf("TouchListSynced 未更新同步时间: %+v", c)
	}
}

func TestLists_SyncBackoffSkipsAutoLoopButAllowsManualTrigger(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Bitable.Enabled = true
	d, err := store.CreateListDef(model.ListDef{Name: "大表问题清单", AppToken: "app1", TableID: "tbl1"})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)
	svc.listFetchFn = func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error) {
		calls.Add(1)
		if shouldFail.Load() {
			return nil, nil, errors.New("1254607 Data not ready")
		}
		return []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"标题": "ok"}}}, nil
	}

	svc.SyncAllLists()
	if !svc.WaitListSync(d.ID, 5*time.Second) {
		t.Fatal("first sync timeout")
	}
	if calls.Load() != 1 {
		t.Fatalf("want 1 call, got %d", calls.Load())
	}

	// During failure cooldown, SyncAllLists should skip this list.
	svc.SyncAllLists()
	if !svc.WaitListSync(d.ID, 5*time.Second) {
		t.Fatal("wait timeout")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected SyncAllLists to respect failure backoff, got %d calls", calls.Load())
	}

	// Explicit manual trigger bypasses auto backoff and clears cooldown on success.
	shouldFail.Store(false)
	if !svc.TriggerListSync(d.ID, model.SeedAdminOpenID) {
		t.Fatal("manual TriggerListSync should run despite auto backoff")
	}
	if !svc.WaitListSync(d.ID, 5*time.Second) {
		t.Fatal("manual sync timeout")
	}
	if calls.Load() != 2 {
		t.Fatalf("want manual sync to execute (2 calls), got %d", calls.Load())
	}
	svc.SyncAllLists()
	if !svc.WaitListSync(d.ID, 5*time.Second) {
		t.Fatal("post-recovery sync timeout")
	}
	if calls.Load() != 3 {
		t.Fatalf("expected cooldown cleared after success (3 calls), got %d", calls.Load())
	}
}
