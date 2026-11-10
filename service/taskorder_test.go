package service

import (
	"errors"
	"testing"

	"ibpc-workbench/model"
)

func TestReorderTasks_Mock(t *testing.T) {
	svc, store := newMockService(t)
	tasks := []*model.Task{
		{ID: "a", BitableRecordID: "recA", SortOrder: 10},
		{ID: "b", BitableRecordID: "recB", SortOrder: 20},
		{ID: "c", BitableRecordID: "recC", SortOrder: 30},
		{ID: "d", BitableRecordID: "recD", SortOrder: 40},
		{ID: "e", BitableRecordID: "recE", SortOrder: 50},
	}
	if err := store.ReplaceTasks(tasks); err != nil {
		t.Fatal(err)
	}
	got := func() map[string]float64 {
		m := map[string]float64{}
		for _, x := range store.GetAllTasks() {
			m[x.ID] = x.SortOrder
		}
		return m
	}
	// 同一分组（a、c、e）内把 e 拖到最前：只在这三个现有值 10/30/50 之间互换，b、d 不动
	if err := svc.ReorderTasks([]string{"e", "a", "c"}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	want := map[string]float64{"e": 10, "a": 30, "c": 50, "b": 20, "d": 40}
	for k, v := range want {
		if got()[k] != v {
			t.Fatalf("%s = %v, want %v (all %v)", k, got()[k], v, got())
		}
	}
	// 不存在 / 重复 → 拒绝
	for _, bad := range [][]string{{"a", "zzz"}, {"a", "a", "b"}} {
		if err := svc.ReorderTasks(bad); !errors.Is(err, ErrReorderStale) {
			t.Fatalf("expected stale for %v, got %v", bad, err)
		}
	}
}

// 现有排序值缺失或重复：顺延补齐，不与其他任务撞值
func TestReorderTasks_RepairsMissingAndDuplicate(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.ReplaceTasks([]*model.Task{
		{ID: "a", BitableRecordID: "recA", SortOrder: 10},
		{ID: "b", BitableRecordID: "recB", SortOrder: 10},
		{ID: "c", BitableRecordID: "recC", SortOrder: 0},
		{ID: "x", BitableRecordID: "recX", SortOrder: 11},
		{ID: "y", BitableRecordID: "recY", SortOrder: 40},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReorderTasks([]string{"c", "b", "a"}); err != nil {
		t.Fatal(err)
	}
	m := map[string]float64{}
	for _, x := range store.GetAllTasks() {
		m[x.ID] = x.SortOrder
	}
	if !(m["c"] < m["b"] && m["b"] < m["a"]) {
		t.Fatalf("order not applied: %v", m)
	}
	if m["x"] != 11 || m["y"] != 40 {
		t.Fatalf("others changed: %v", m)
	}
	seen := map[float64]string{}
	for id, v := range m {
		if o, dup := seen[v]; dup {
			t.Fatalf("duplicate %v for %s and %s", v, id, o)
		}
		seen[v] = id
	}
}

// 新行补排序：功能菜单组里还没有值（这里都无功能菜单=同属空值组，组末即整表末尾）→ 排到整表末尾；失效父记录清空
func TestFillMissingSortOrders_DanglingParentIsRoot(t *testing.T) {
	svc, _ := newMockService(t)
	tasks := []*model.Task{
		{BitableRecordID: "recA", ParentRecordID: "recGone", SortOrder: 10, SeqNo: 1},
		{BitableRecordID: "recB", ParentRecordID: "recGone2", SortOrder: 490, SeqNo: 2},
		{BitableRecordID: "recC", SortOrder: 0, SeqNo: 124},
		{BitableRecordID: "recD", SortOrder: 0, SeqNo: 123},
	}
	svc.fillMissingSortOrders(tasks, "排序", "") // mock 模式回写失败只记日志
	if tasks[3].SortOrder != 500 || tasks[2].SortOrder != 510 {
		t.Fatalf("got D=%v C=%v, want 500/510", tasks[3].SortOrder, tasks[2].SortOrder)
	}
	if tasks[0].ParentRecordID != "" || tasks[1].ParentRecordID != "" {
		t.Fatalf("dangling parent not cleared")
	}
}
