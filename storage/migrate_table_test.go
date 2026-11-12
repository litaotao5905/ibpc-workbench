package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestMigrateTableSwitch(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceTasks([]*model.Task{
		{ID: "old1", BitableRecordID: "recOld1", Title: "我的蓝筹 （PC）", Code: "DEV-001"},
		{ID: "old2", BitableRecordID: "recOld2", Title: "无对应项", Code: "DEV-002"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*model.Conversation{
		{ID: "c1", TaskID: "old1", TaskCode: "DEV-001"},
		{ID: "c2", TaskID: "old2", TaskCode: "DEV-002"},
		{ID: "c3"},
	} {
		store.data.Conversations[c.ID] = c
	}
	store.data.WorkspaceLinks = map[string]map[string][]model.WorkspaceLink{"ou_a": {"task:old1": {{ID: "w1"}}, "conv:c1": {{ID: "w2"}}}}
	if err := store.ReplaceTasks([]*model.Task{
		{ID: "task_bt_recNew1", BitableRecordID: "recNew1", Title: "我的蓝筹（pc）", Code: "DEV-ew1", CodeHidden: true},
		{ID: "task_bt_recNew2", BitableRecordID: "recNew2", Title: "团队蓝筹（PC）", Code: "DEV-ew2", CodeHidden: true},
	}); err != nil {
		t.Fatal(err)
	}
	c1, c2 := store.data.Conversations["c1"], store.data.Conversations["c2"]
	if c1.TaskID != "task_bt_recNew1" || c1.TaskCode != "DEV-ew1" {
		t.Fatalf("c1 not migrated: %+v", c1)
	}
	if c2.TaskID != "" || len(c2.TaskIDs) != 0 || c2.TaskCode != "" {
		t.Fatalf("c2 should become general: %+v", c2)
	}
	if len(store.GetWorkspaceLinks("ou_a", "task:task_bt_recNew1")) != 1 || len(store.GetWorkspaceLinks("ou_a", "task:old1")) != 0 || len(store.GetWorkspaceLinks("ou_a", "conv:c1")) != 1 {
		t.Fatalf("workspace links not moved: %+v", store.data.WorkspaceLinks)
	}
	// 同一张表的正常同步（记录 ID 有重叠）不触发迁移
	store.data.Conversations["c1"].TaskID = "task_bt_recNew2"
	if err := store.ReplaceTasks([]*model.Task{{ID: "task_bt_recNew2", BitableRecordID: "recNew2", Title: "团队蓝筹（PC）", Code: "DEV-ew2", CodeHidden: true}}); err != nil {
		t.Fatal(err)
	}
	if store.data.Conversations["c1"].TaskID != "task_bt_recNew2" {
		t.Fatalf("normal sync must not touch bindings: %+v", store.data.Conversations["c1"])
	}
}
