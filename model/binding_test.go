package model

import (
	"slices"
	"testing"
)

func TestNormalizeBinding_MigratesLegacyAndDedupes(t *testing.T) {
	c := &Conversation{TaskID: "t1", TaskCode: "DEV-001"}
	c.NormalizeBinding()
	if !slices.Equal(c.TaskIDs, []string{"t1"}) || !slices.Equal(c.TaskCodes, []string{"DEV-001"}) || c.TaskID != "t1" {
		t.Fatalf("旧数据应迁移为单元素列表: %+v", c)
	}

	c = &Conversation{TaskIDs: []string{"t2", "", "general", "t2", "t3"}, TaskCodes: []string{"DEV-002", "x", "y", "DEV-002"}}
	c.NormalizeBinding()
	if !slices.Equal(c.TaskIDs, []string{"t2", "t3"}) || !slices.Equal(c.TaskCodes, []string{"DEV-002", ""}) {
		t.Fatalf("应去空去重并补齐编号: %+v", c)
	}
	if c.TaskID != "t2" || c.TaskCode != "DEV-002" {
		t.Fatalf("主开发项应为第一个: %+v", c)
	}

	// 只有编号的旧绑定：保留编号，列表为空
	c = &Conversation{TaskCode: "DEV-009"}
	c.NormalizeBinding()
	if len(c.TaskIDs) != 0 || c.TaskCode != "DEV-009" || !c.HasBinding() {
		t.Fatalf("只有编号的旧绑定应保留: %+v", c)
	}
	if !c.BoundTo("x", "DEV-009") {
		t.Fatal("只有编号的旧绑定应按编号归属")
	}

	c = &Conversation{TaskID: "none"}
	c.NormalizeBinding()
	if c.HasBinding() {
		t.Fatalf("none 不算绑定: %+v", c)
	}
}

func TestBoundToAnyAndSetBinding(t *testing.T) {
	c := &Conversation{}
	if !c.SetBinding([]string{"a", "b", "c"}, []string{"DEV-1", "DEV-2", "DEV-3"}) {
		t.Fatal("首次绑定应返回有变化")
	}
	for _, tc := range []struct {
		id, code string
		want     bool
	}{{"a", "", true}, {"c", "", true}, {"", "DEV-2", true}, {"z", "DEV-9", false}, {"", "", false}} {
		if got := c.BoundTo(tc.id, tc.code); got != tc.want {
			t.Errorf("BoundTo(%q,%q)=%v", tc.id, tc.code, got)
		}
	}
	if c.SetBinding([]string{"a", "b", "c"}, []string{"DEV-1", "DEV-2", "DEV-3"}) {
		t.Fatal("相同绑定不应算变化")
	}
	if !c.SetBinding([]string{"b"}, []string{"DEV-2"}) || c.TaskID != "b" || c.TaskCode != "DEV-2" {
		t.Fatalf("删除后主开发项应更新: %+v", c)
	}
	if !c.SetBinding(nil, nil) || c.HasBinding() || c.TaskID != "" || c.TaskCode != "" {
		t.Fatalf("清空后应无绑定: %+v", c)
	}
	// 只有编号的旧绑定清空也算变化
	legacy := &Conversation{TaskCode: "DEV-7"}
	if !legacy.SetBinding(nil, nil) || legacy.HasBinding() {
		t.Fatalf("旧编号绑定清空应算变化: %+v", legacy)
	}
}

func TestConversationCloneIsDeep(t *testing.T) {
	c := &Conversation{TaskIDs: []string{"a"}, TaskCodes: []string{"A"}, TaskRowLinks: []string{"r"}}
	cp := c.Clone()
	cp.TaskIDs[0], cp.TaskCodes[0], cp.TaskRowLinks[0] = "x", "X", "y"
	if c.TaskIDs[0] != "a" || c.TaskCodes[0] != "A" || c.TaskRowLinks[0] != "r" {
		t.Fatal("Clone 应深拷贝切片")
	}
}
