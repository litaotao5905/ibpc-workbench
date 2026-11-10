package service

import (
	"errors"
	"testing"

	"ibpc-workbench/model"
)

func TestReorderTasks_Mock(t *testing.T) {
	svc, store := newMockService(t)
	tasks := []*model.Task{
		{ID: "task_bt_recA", BitableRecordID: "recA", SortOrder: 10},
		{ID: "task_bt_recB", BitableRecordID: "recB", SortOrder: 20},
		{ID: "task_bt_recC", BitableRecordID: "recC", SortOrder: 30},
		{ID: "task_bt_recC1", BitableRecordID: "recC1", ParentRecordID: "recC", SortOrder: 10},
		{ID: "task_bt_recC2", BitableRecordID: "recC2", ParentRecordID: "recC", SortOrder: 20},
		{ID: "task_bt_recX", BitableRecordID: "recX", ParentRecordID: "recGone", SortOrder: 40}, // 父项不在清单：按一级
	}
	if err := store.ReplaceTasks(tasks); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReorderTasks("", []string{"task_bt_recC", "task_bt_recX", "task_bt_recA", "task_bt_recB"}); err != nil {
		t.Fatalf("reorder roots: %v", err)
	}
	if err := svc.ReorderTasks("recC", []string{"task_bt_recC2", "task_bt_recC1"}); err != nil {
		t.Fatalf("reorder children: %v", err)
	}
	got := map[string]float64{}
	for _, x := range store.GetAllTasks() {
		got[x.ID] = x.SortOrder
	}
	want := map[string]float64{"task_bt_recC": 10, "task_bt_recX": 20, "task_bt_recA": 30, "task_bt_recB": 40, "task_bt_recC2": 10, "task_bt_recC1": 20}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v (all %v)", k, got[k], v, got)
		}
	}
	// 列表不完整 / 混入别组 / 重复 → 拒绝
	for _, bad := range [][]string{
		{"task_bt_recC", "task_bt_recA", "task_bt_recB"},
		{"task_bt_recC", "task_bt_recX", "task_bt_recA", "task_bt_recC1"},
		{"task_bt_recC", "task_bt_recC", "task_bt_recA", "task_bt_recB"},
	} {
		if err := svc.ReorderTasks("", bad); !errors.Is(err, ErrReorderStale) {
			t.Fatalf("expected stale for %v, got %v", bad, err)
		}
	}
}

// 新行补排序：父记录已不在清单的行算一级，新行排到一级末尾
func TestFillMissingSortOrders_DanglingParentIsRoot(t *testing.T) {
	svc, _ := newMockService(t)
	tasks := []*model.Task{
		{BitableRecordID: "recA", ParentRecordID: "recGone", SortOrder: 10, SeqNo: 1},
		{BitableRecordID: "recB", ParentRecordID: "recGone2", SortOrder: 490, SeqNo: 2},
		{BitableRecordID: "recC", SortOrder: 0, SeqNo: 124},
		{BitableRecordID: "recD", SortOrder: 0, SeqNo: 123},
	}
	svc.fillMissingSortOrders(tasks, "排序") // mock 模式回写失败只记日志
	if tasks[3].SortOrder != 500 || tasks[2].SortOrder != 510 {
		t.Fatalf("got D=%v C=%v, want 500/510", tasks[3].SortOrder, tasks[2].SortOrder)
	}
	if tasks[0].ParentRecordID != "" || tasks[1].ParentRecordID != "" {
		t.Fatalf("dangling parent not cleared")
	}
}
