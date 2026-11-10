package service

import (
	"sync"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestSortWritebackCoalescesAndOverrides(t *testing.T) {
	old := sortWritebackDebounce
	sortWritebackDebounce = 20 * time.Millisecond
	defer func() { sortWritebackDebounce = old }()

	var mu sync.Mutex
	var calls []map[string]float64
	release := make(chan struct{})
	s := &WorkbenchService{}
	s.sortWriteFn = func(field string, v map[string]float64) error {
		<-release
		mu.Lock()
		defer mu.Unlock()
		cp := map[string]float64{}
		for k, x := range v {
			cp[k] = x
		}
		calls = append(calls, cp)
		return nil
	}

	start := time.Now()
	s.queueSortWriteback("排序", map[string]float64{"r1": 10, "r2": 20})
	s.queueSortWriteback("排序", map[string]float64{"r1": 30})
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("入队不应阻塞")
	}
	// 回写尚未完成时，同步结果要被队列里的新值覆盖
	time.Sleep(60 * time.Millisecond)
	tasks := []*model.Task{{BitableRecordID: "r1", SortOrder: 1}, {BitableRecordID: "r2", SortOrder: 2}, {BitableRecordID: "r3", SortOrder: 3}}
	s.applyPendingSortOrders(tasks)
	if tasks[0].SortOrder != 30 || tasks[1].SortOrder != 20 || tasks[2].SortOrder != 3 {
		t.Fatalf("覆盖结果不对: %v %v %v", tasks[0].SortOrder, tasks[1].SortOrder, tasks[2].SortOrder)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0]["r1"] != 30 || calls[0]["r2"] != 20 {
		t.Fatalf("应合并为一次回写且取后到的值: %v", calls)
	}
}
