package storage

import (
	"path/filepath"
	"testing"

	"ibpc-workbench/model"
)

func tk(rid string, seq int) *model.Task {
	return &model.Task{ID: "task_bt_" + rid, BitableRecordID: rid, SeqNo: seq, Code: "原编号"}
}

func codes(s *Store) map[string]string {
	out := map[string]string{}
	for _, t := range s.GetAllTasks() {
		out[t.BitableRecordID] = t.Code
	}
	return out
}

// 首次沿用原序号；之后新记录取最大号+1；删除的编号不回收；原序号被占用时另分配
func TestAssignTaskNumbers(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceTasks([]*model.Task{tk("recA", 66), tk("recB", 72), tk("recC", 0)}); err != nil {
		t.Fatal(err)
	}
	c := codes(s)
	if c["recA"] != "DEV-066" || c["recB"] != "DEV-072" || c["recC"] != "DEV-073" {
		t.Fatalf("first assign: %v", c)
	}
	// 删掉 recB（72 不回收）；新增 recD（原序号 66 已被占用）、recE（无序号）；recA 的序号字段变了也不影响
	if err := s.ReplaceTasks([]*model.Task{tk("recA", 1), tk("recC", 0), tk("recD", 66), tk("recE", 0)}); err != nil {
		t.Fatal(err)
	}
	c = codes(s)
	if c["recA"] != "DEV-066" || c["recC"] != "DEV-073" || c["recD"] != "DEV-074" || c["recE"] != "DEV-075" {
		t.Fatalf("second assign: %v", c)
	}
	if err := s.ReplaceTasks([]*model.Task{tk("recB", 72)}); err != nil {
		t.Fatal(err)
	}
	if c = codes(s); c["recB"] != "DEV-072" {
		t.Fatalf("restored record keeps number: %v", c)
	}
	// 落盘后重新加载，映射仍在
	s2, err := NewStore(filepath.Dir(s.filePath))
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.ReplaceTasks([]*model.Task{tk("recF", 0)}); err != nil {
		t.Fatal(err)
	}
	if c := codes(s2); c["recF"] != "DEV-076" {
		t.Fatalf("after reload: %v", c)
	}
	// 非多维表格任务保持原编号
	if err := s.ReplaceTasks([]*model.Task{{ID: "task_001", Code: "DEV-DEMO"}}); err != nil {
		t.Fatal(err)
	}
	for _, x := range s.GetAllTasks() {
		if x.Code != "DEV-DEMO" {
			t.Fatalf("demo code changed: %s", x.Code)
		}
	}
}
