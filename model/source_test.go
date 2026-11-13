package model

import "testing"

func TestNormalizeSources_MigratesLegacyAndDedupes(t *testing.T) {
	c := &Conversation{SourceListID: "l1", SourceRecordID: "r1",
		SourceItems: []SourceItem{{ListID: "l1", RecordID: "r1", Title: "甲"}, {ListID: "dev", RecordID: "x"}, {ListID: "l2", RecordID: ""}, {ListID: "l2", RecordID: "r2"}}}
	c.NormalizeSources()
	if c.SourceListID != "" || c.SourceRecordID != "" {
		t.Fatalf("旧字段应清空: %+v", c)
	}
	if len(c.SourceItems) != 3 || c.SourceItems[0] != (SourceItem{"l1", "r1", "甲"}) || c.SourceItems[1] != (SourceItem{ListID: "dev", RecordID: "x"}) || c.SourceItems[2].RecordID != "r2" {
		t.Fatalf("迁移/去重不对: %+v", c.SourceItems)
	}
	if !c.HasSource("l2", "r2") || c.HasSource("l2", "r9") {
		t.Fatal("HasSource 不对")
	}
	cp := c.Clone()
	cp.SourceItems[0].Title = "改"
	if c.SourceItems[0].Title != "甲" {
		t.Fatal("Clone 应深拷贝 SourceItems")
	}
}
