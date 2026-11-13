package model

import "testing"

func TestNormalizeBindingMirrorsDevSourceItems(t *testing.T) {
	c := &Conversation{
		TaskIDs:     []string{"task_bt_recA", "task_bt_recB", "task_demo"},
		TaskCodes:   []string{"DEV-001", "DEV-002", ""},
		SourceItems: []SourceItem{{ListID: "l1", RecordID: "r1", Title: "x"}, {ListID: DevListID, RecordID: "recB", Title: "旧标题"}, {ListID: DevListID, RecordID: "gone"}},
	}
	c.NormalizeBinding()
	c.NormalizeSources()
	want := []SourceItem{{DevListID, "recA", "DEV-001"}, {DevListID, "recB", "旧标题"}, {"l1", "r1", "x"}}
	if len(c.SourceItems) != len(want) {
		t.Fatalf("got %+v", c.SourceItems)
	}
	for i := range want {
		if c.SourceItems[i] != want[i] {
			t.Fatalf("item %d = %+v, want %+v", i, c.SourceItems[i], want[i])
		}
	}
	// 幂等
	c.NormalizeBinding()
	if got := c.DevRecordIDs(); len(got) != 2 || got[0] != "recA" || got[1] != "recB" {
		t.Fatalf("dev ids %v", got)
	}
	// 解绑后开发清单条目随之清空
	c.SetBinding(nil, nil)
	if len(c.DevRecordIDs()) != 0 || len(c.SourceItems) != 1 {
		t.Fatalf("after unbind %+v", c.SourceItems)
	}
}
