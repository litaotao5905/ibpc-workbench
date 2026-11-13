package model

import (
	"slices"
	"testing"
)

// 旧版开发项绑定迁移进 source_items：task_bt_ 前缀去掉、无前缀（模拟数据）原样使用、旧字段清空、幂等
func TestNormalizeBindingMigratesLegacyTaskIDs(t *testing.T) {
	c := &Conversation{
		TaskID: "task_bt_recA", TaskCode: "DEV-001",
		TaskIDs:     []string{"task_bt_recA", "task_001", "general", "task_bt_recA"},
		TaskCodes:   []string{"DEV-001", "iBPC-DEV-2026-001", "", "DEV-001"},
		SourceItems: []SourceItem{{ListID: "l1", RecordID: "r1", Title: "x"}, {ListID: DevListID, RecordID: "recB", Title: "已有"}},
	}
	c.NormalizeBinding()
	want := []SourceItem{{DevListID, "recA", "DEV-001"}, {DevListID, "task_001", "iBPC-DEV-2026-001"}, {DevListID, "recB", "已有"}, {"l1", "r1", "x"}}
	if !slices.Equal(c.SourceItems, want) {
		t.Fatalf("got %+v", c.SourceItems)
	}
	if c.TaskID != "" || c.TaskCode != "" || c.TaskIDs != nil || c.TaskCodes != nil {
		t.Fatalf("旧字段应清空: %+v", c)
	}
	c.NormalizeBinding()
	if !slices.Equal(c.SourceItems, want) {
		t.Fatalf("非幂等: %+v", c.SourceItems)
	}
	if got := c.DevRecordIDs(); !slices.Equal(got, []string{"recA", "task_001", "recB"}) {
		t.Fatalf("dev ids %v", got)
	}
}

// 只有旧版 TaskID（无列表）也能迁移；只有编号没有 ID 的旧绑定丢弃
func TestNormalizeBindingSingleAndCodeOnly(t *testing.T) {
	c := &Conversation{TaskID: "task_bt_recZ", TaskCode: "DEV-9"}
	c.NormalizeBinding()
	if !slices.Equal(c.SourceItems, []SourceItem{{DevListID, "recZ", "DEV-9"}}) {
		t.Fatalf("got %+v", c.SourceItems)
	}
	d := &Conversation{TaskCode: "DEV-9"}
	d.NormalizeBinding()
	if d.HasBinding() || d.TaskCode != "" {
		t.Fatalf("只有编号的旧绑定应丢弃: %+v", d)
	}
}

func TestSetDevBindingKeepsOtherLists(t *testing.T) {
	c := &Conversation{SourceItems: []SourceItem{{DevListID, "a", ""}, {"l1", "r1", "x"}}}
	if !c.SetDevBinding([]SourceItem{{RecordID: "b", Title: "B"}}) {
		t.Fatal("应报告变化")
	}
	if !slices.Equal(c.SourceItems, []SourceItem{{DevListID, "b", "B"}, {"l1", "r1", "x"}}) {
		t.Fatalf("got %+v", c.SourceItems)
	}
	if c.SetDevBinding([]SourceItem{{RecordID: "b"}}) {
		t.Fatal("集合未变不应报告变化")
	}
	c.SetDevBinding(nil)
	if len(c.DevRecordIDs()) != 0 || len(c.SourceItems) != 1 {
		t.Fatalf("清空开发清单条目后 %+v", c.SourceItems)
	}
}

func TestConversationCloneIsDeep(t *testing.T) {
	c := &Conversation{SourceItems: []SourceItem{{DevListID, "a", ""}}, TaskRowLinks: []string{"a"}}
	cp := c.Clone()
	cp.SourceItems[0].RecordID = "z"
	cp.TaskRowLinks[0] = "z"
	if c.SourceItems[0].RecordID != "a" || c.TaskRowLinks[0] != "a" {
		t.Fatal("Clone 应深拷贝")
	}
}
