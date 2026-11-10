package service

import (
	"testing"
	"time"

	"ibpc-workbench/model"
)

// 手动刷新排队等锁期间已有全量同步成功完成：直接复用，不再重复拉飞书
func TestSyncFromBitableAfter_ReuseFreshFullSync(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.ReplaceTasks([]*model.Task{{ID: "a"}, {ID: "b"}, {ID: "c"}}); err != nil {
		t.Fatal(err)
	}
	clicked := time.Now()
	svc.bitableMu.Lock()
	svc.bitableLastFullOK = clicked.Add(2 * time.Second)
	svc.bitableMu.Unlock()

	n, reused, err := svc.SyncFromBitableAfter(false, true, clicked)
	if err != nil || !reused || n != 3 {
		t.Fatalf("want reused 3, got n=%d reused=%v err=%v", n, reused, err)
	}
	// 全量同步早于点击：必须重新同步
	if _, reused, _ = svc.SyncFromBitableAfter(false, true, clicked.Add(time.Minute)); reused {
		t.Fatal("stale full sync must not be reused")
	}
	// 只看我的不复用
	if _, reused, _ = svc.SyncFromBitableAfter(true, true, clicked); reused {
		t.Fatal("only_mine must not reuse")
	}
	// 无到达时间（旧调用方）不复用
	if _, reused, _ = svc.SyncFromBitableAfter(false, true, time.Time{}); reused {
		t.Fatal("zero requestedAt must not reuse")
	}
}
