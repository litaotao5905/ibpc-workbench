package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestWorkspaceLinksPerUserAndScope(t *testing.T) {
	store, dir := newSeededStore(t)
	l := model.WorkspaceLink{Source: "drive", Kind: "folder", Token: "fldAAAAAAAA1", Name: "资料"}

	a1, err := store.AddWorkspaceLink("ou_a", "conv:c1", l)
	if err != nil || a1.ID == "" {
		t.Fatalf("add: %+v %v", a1, err)
	}
	// 同一对象重复关联不新增
	a2, _ := store.AddWorkspaceLink("ou_a", "conv:c1", l)
	if a2.ID != a1.ID || len(store.GetWorkspaceLinks("ou_a", "conv:c1")) != 1 {
		t.Fatal("重复关联应去重")
	}
	// 每人独立、每个范围独立
	if len(store.GetWorkspaceLinks("ou_b", "conv:c1")) != 0 || len(store.GetWorkspaceLinks("ou_a", "item:dev:t1")) != 0 {
		t.Fatal("关联应按人、按范围隔离")
	}
	_, _ = store.AddWorkspaceLink("ou_a", "item:dev:t1", model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: "123", Name: "知识库"})
	// 别人不能删我的
	_ = store.RemoveWorkspaceLink("ou_b", "conv:c1", a1.ID)
	if len(store.GetWorkspaceLinks("ou_a", "conv:c1")) != 1 {
		t.Fatal("不应能删别人的关联")
	}
	// 持久化
	again, err := NewStore(dir)
	if err != nil || len(again.GetWorkspaceLinks("ou_a", "item:dev:t1")) != 1 {
		t.Fatalf("未持久化: %v", err)
	}
	_ = store.RemoveWorkspaceLink("ou_a", "conv:c1", a1.ID)
	if len(store.GetWorkspaceLinks("ou_a", "conv:c1")) != 0 {
		t.Fatal("取消关联失败")
	}
}
