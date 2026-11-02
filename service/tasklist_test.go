package service

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func waitBitableIdle(t *testing.T, svc *WorkbenchService) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !svc.bitableSyncInFlight() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("开发清单后台同步未在 3 秒内结束")
}

func TestGetStatusOptions_OnlineReadsCacheWithoutFeishu(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Bitable.AppToken = "bascnREALTOKEN"
	cfg.Bitable.TableID = "tblDev"

	release := make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(func() {
		letGo()
		srv.Close()
	})
	cfg.Feishu.BaseURL = srv.URL

	if err := store.SaveBitableFields([]model.BitableField{
		{FieldName: "开发状态", Type: 3, Options: []string{"未开始", "已完成"}},
	}); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	opts, err := svc.GetStatusOptions()
	if err != nil {
		t.Fatalf("GetStatusOptions: %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("读取状态选项不应等待飞书，耗时 %s", time.Since(start))
	}
	if len(opts) != 2 || opts[0] != "未开始" || opts[1] != "已完成" {
		t.Fatalf("options = %v", opts)
	}
	opts[0] = "被改"
	again, err := svc.GetStatusOptions()
	if err != nil || again[0] != "未开始" {
		t.Fatalf("应返回副本: %v %v", again, err)
	}
}

func TestListTasks_ReturnsCacheWhileFeishuHangs(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "test_secret"
	cfg.Bitable.AppToken = "bascnREALTOKEN"
	cfg.Bitable.TableID = "tblDev"

	prevLead := bitableRefreshLead
	bitableRefreshLead = 0
	t.Cleanup(func() { bitableRefreshLead = prevLead })

	release := make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	var calls int32
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
		}
		<-release
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	t.Cleanup(func() {
		letGo()
		srv.Close()
		waitBitableIdle(t, svc)
	})
	cfg.Feishu.BaseURL = srv.URL

	done := make(chan struct{})
	var tasks []*model.Task
	var syncing bool
	go func() {
		tasks, syncing = svc.ListTasks(false, "", "李涛涛", "ou_test")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("有本地缓存时 ListTasks 不应等待飞书")
	}
	if !syncing {
		t.Fatal("距上次同步已久，应在后台刷新")
	}
	if len(tasks) == 0 {
		t.Fatal("应立刻返回本地开发项")
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("后台同步没有去拉飞书")
	}

	again := make(chan bool, 1)
	go func() {
		_, syncing2 := svc.ListTasks(false, "", "李涛涛", "ou_test")
		again <- syncing2
	}()
	select {
	case syncing2 := <-again:
		if !syncing2 {
			t.Fatal("同步进行中再次打开应仍标记 syncing，且不能再起一个拉取")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("同步进行中再次列出开发清单被堵住")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("进行中不应再打飞书，calls=%d", n)
	}

	letGo()
	waitBitableIdle(t, svc)

	_, syncing3 := svc.ListTasks(false, "", "李涛涛", "ou_test")
	if syncing3 {
		t.Fatal("刚同步过（含失败冷却）不应立刻再拉飞书")
	}
	if got := svc.GetTasks(false, ""); len(got) != len(tasks) {
		t.Fatalf("飞书失败后应保留本地开发项: %d -> %d", len(tasks), len(got))
	}
}
