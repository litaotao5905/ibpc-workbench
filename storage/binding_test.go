package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// 旧数据只有 task_id / task_code：加载后迁移为绑定列表；只有编号的按编号找回 ID；多绑定任一项匹配即归属。
func TestLoad_MigratesLegacyBindingsAndMultiMembership(t *testing.T) {
	dir := t.TempDir()
	raw := `{
  "tasks": {
    "task_bt_r1": {"id": "task_bt_r1", "code": "DEV-001", "bitable_record_id": "r1"},
    "task_bt_r2": {"id": "task_bt_r2", "code": "DEV-002", "bitable_record_id": "r2"},
    "task_bt_r3": {"id": "task_bt_r3", "code": "DEV-003", "bitable_record_id": "r3"}
  },
  "conversations": {
    "c_old": {"id": "c_old", "task_id": "task_bt_r1", "task_code": "DEV-001", "title": "旧"},
    "c_code": {"id": "c_code", "task_code": "DEV-002", "title": "只有编号"},
    "c_multi": {"id": "c_multi", "task_id": "task_bt_r2", "task_code": "DEV-002", "task_ids": ["task_bt_r2", "task_bt_r3"], "task_codes": ["DEV-002", "DEV-003"], "title": "多"},
    "c_none": {"id": "c_none", "title": "通用"}
  },
  "messages": {}
}`
	if err := os.WriteFile(filepath.Join(dir, "workbench_store.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := s.GetConversationByID("c_old")
	if !slices.Equal(old.TaskIDs, []string{"task_bt_r1"}) || !slices.Equal(old.TaskCodes, []string{"DEV-001"}) {
		t.Fatalf("旧绑定未迁移: %+v", old)
	}
	code := s.GetConversationByID("c_code")
	if code.TaskID != "task_bt_r2" || !slices.Equal(code.TaskIDs, []string{"task_bt_r2"}) {
		t.Fatalf("只有编号的旧绑定应找回 ID: %+v", code)
	}
	ids := func(taskID string) []string {
		var out []string
		for _, c := range s.GetConversationsByTask(taskID, "") {
			out = append(out, c.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := ids("task_bt_r2"); !slices.Equal(got, []string{"c_code", "c_multi"}) {
		t.Fatalf("DEV-002 会话 = %v", got)
	}
	if got := ids("task_bt_r3"); !slices.Equal(got, []string{"c_multi"}) {
		t.Fatalf("DEV-003 会话 = %v", got)
	}
	if got := s.GetConversationsByTask("", "DEV-003"); len(got) != 1 || got[0].ID != "c_multi" {
		t.Fatalf("按编号查 DEV-003 = %v", got)
	}
	if n := s.GetTaskByID("task_bt_r3").ConversationCount; n != 1 {
		t.Fatalf("DEV-003 会话数 = %d", n)
	}
	gen := s.GetGeneralConversations()
	if len(gen) != 1 || gen[0].ID != "c_none" {
		t.Fatalf("通用会话 = %v", gen)
	}
	// 读接口返回副本：改切片不影响内部
	m := s.GetConversationByID("c_multi")
	m.TaskIDs[0] = "x"
	if s.GetConversationByID("c_multi").TaskIDs[0] != "task_bt_r2" {
		t.Fatal("读接口应返回深拷贝")
	}
}
