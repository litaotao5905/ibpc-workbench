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
