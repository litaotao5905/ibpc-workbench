package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"ibpc-workbench/model"
)

// 旧数据：tasks 转成开发清单缓存、task_id/task_ids 转成 source_items(dev)、task: 工作区范围改 item:dev:，
// 首次迁移前备份原文件；按条目查会话与通用会话都按新绑定。
func TestLoad_MigratesLegacyDevListAndBindings(t *testing.T) {
	dir := t.TempDir()
	raw := `{
  "bitable_fields": [{"field_name": "任务名称", "type": 1, "is_primary": true}, {"field_name": "负责人", "type": 1}, {"field_name": "父记录", "type": 18}],
  "tasks": {
    "task_bt_r1": {"id": "task_bt_r1", "code": "DEV-001", "bitable_record_id": "r1", "sort_order": 20, "fields": {"任务名称": "甲", "负责人": "张三"}},
    "task_bt_r2": {"id": "task_bt_r2", "code": "DEV-002", "bitable_record_id": "r2", "sort_order": 10, "fields": {"任务名称": "乙"}},
    "task_bt_r3": {"id": "task_bt_r3", "code": "DEV-003", "bitable_record_id": "r3", "parent_record_id": "r1", "fields": {"任务名称": "丙", "备注": "x"}}
  },
  "conversations": {
    "c_old": {"id": "c_old", "task_id": "task_bt_r1", "task_code": "DEV-001", "title": "旧"},
    "c_code": {"id": "c_code", "task_code": "DEV-002", "title": "只有编号"},
    "c_multi": {"id": "c_multi", "task_id": "task_bt_r2", "task_code": "DEV-002", "task_ids": ["task_bt_r2", "task_bt_r3"], "task_codes": ["DEV-002", "DEV-003"], "title": "多"},
    "c_none": {"id": "c_none", "title": "通用"}
  },
  "workspace_links": {"ou_a": {"task:task_bt_r3": [{"id": "w1", "url": "https://x"}]}},
  "messages": {}
}`
	file := filepath.Join(dir, "workbench_store.json")
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file + ".bak-q48"); err != nil || string(b) != raw {
		t.Fatalf("迁移前应备份原文件: %v", err)
	}
	cache := s.GetListCache(model.DevListID)
	var rids []string
	for _, r := range cache.Records {
		rids = append(rids, r.RecordID)
	}
	if !slices.Equal(rids, []string{"r2", "r1", "r3"}) { // 按旧排序值，未设置的排最后
		t.Fatalf("开发清单条目顺序 = %v", rids)
	}
	if cache.Records[1].Fields["负责人"] != "张三" || cache.Records[2].Fields["备注"] != "x" {
		t.Fatalf("字段值 = %+v", cache.Records)
	}
	if got := cache.Records[2].LinkIDs["父记录"]; len(got) != 1 || got[0] != "r1" {
		t.Fatalf("父记录应带入 link_ids: %+v", cache.Records[2])
	}
	if len(cache.Fields) != 4 || cache.Fields[0].Name != "任务名称" || !cache.Fields[0].Primary {
		t.Fatalf("字段定义 = %+v", cache.Fields)
	}

	if got := s.GetConversationByID("c_old").DevRecordIDs(); !slices.Equal(got, []string{"r1"}) {
		t.Fatalf("c_old = %v", got)
	}
	if s.GetConversationByID("c_code").HasBinding() {
		t.Fatal("只有编号的旧绑定应丢弃")
	}
	ids := func(rid string) []string {
		var out []string
		for _, c := range s.GetConversationsBySource(model.DevListID, rid) {
			out = append(out, c.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := ids("r2"); !slices.Equal(got, []string{"c_multi"}) {
		t.Fatalf("r2 会话 = %v", got)
	}
	if got := ids("r3"); !slices.Equal(got, []string{"c_multi"}) {
		t.Fatalf("r3 会话 = %v", got)
	}
	gen := s.GetGeneralConversations()
	var genIDs []string
	for _, c := range gen {
		genIDs = append(genIDs, c.ID)
	}
	slices.Sort(genIDs)
	if !slices.Equal(genIDs, []string{"c_code", "c_none"}) {
		t.Fatalf("通用会话 = %v", genIDs)
	}
	if links := s.GetWorkspaceLinks("ou_a", "item:dev:r3"); len(links) != 1 {
		t.Fatalf("工作区关联应迁到 item:dev:r3: %v", links)
	}
	// 读接口返回副本
	m := s.GetConversationByID("c_multi")
	m.SourceItems[0].RecordID = "x"
	if s.GetConversationByID("c_multi").SourceItems[0].RecordID != "r2" {
		t.Fatal("读接口应返回深拷贝")
	}

	// 重启：已落盘，不再迁移、不覆盖备份、数据一致
	_ = os.WriteFile(file+".bak-q48", []byte("keep"), 0o600)
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file + ".bak-q48"); string(b) != "keep" {
		t.Fatal("已有备份不应被覆盖")
	}
	if got := s2.GetConversationByID("c_multi").DevRecordIDs(); !slices.Equal(got, []string{"r2", "r3"}) {
		t.Fatalf("重启后 c_multi = %v", got)
	}
	if n := len(s2.GetListCache(model.DevListID).Records); n != 3 {
		t.Fatalf("重启后开发清单条目 = %d", n)
	}
}
