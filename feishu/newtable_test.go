package feishu

import (
	"testing"

	"ibpc-workbench/config"
)

func newTableMapping() config.FieldMapping {
	return config.FieldMapping{
		Title:       "详细功能点/功能页面",
		Description: "功能点简要说明",
		Status:      "总开发状态",
		Assignee:    "后端技术,前端技术",
		Deadline:    "前端计划完成时间,后端计划完成时间",
		Module:      "模块",
		Parent:      "父记录",
	}
}

func TestMapRecordNewTable(t *testing.T) {
	b := &BitableService{}
	item := bitableRecordItem{RecordID: "reczz28WJBLLQZUm", Fields: map[string]interface{}{
		"详细功能点/功能页面": "我的蓝筹（PC）",
		"功能点简要说明":    "员工填写",
		"总开发状态":      []interface{}{"20%"},
		"后端技术":       []interface{}{map[string]interface{}{"id": "ou_a", "name": "陶雨"}},
		"前端技术":       []interface{}{map[string]interface{}{"id": "ou_b", "name": "熊小亮"}},
		"前端计划完成时间":   float64(1794499200000), // 2026-11-13
		"后端计划完成时间":   float64(1794585600000), // 2026-11-14
		"模块":         []interface{}{"蓝筹"},
		"创建人":        []interface{}{map[string]interface{}{"id": "ou_c", "name": "创建者"}},
	}}
	task := b.mapRecordToTask(item, newTableMapping())
	if !task.CodeHidden || task.Code != "DEV-LLQZUm" && len(task.Code) < 5 {
		t.Fatalf("code=%q hidden=%v", task.Code, task.CodeHidden)
	}
	if task.Title != "我的蓝筹（PC）" || task.Module != "蓝筹" || task.Description != "员工填写" {
		t.Fatalf("title/module/desc: %+v", task)
	}
	if task.Assignee != "陶雨, 熊小亮" && task.Assignee != "陶雨,熊小亮" && task.Assignee != "陶雨、熊小亮" {
		t.Fatalf("assignee=%q", task.Assignee)
	}
	if task.Deadline != "2026-11-14" {
		t.Fatalf("deadline=%q (want later of two)", task.Deadline)
	}
	if task.Progress != 20 {
		t.Fatalf("progress=%d", task.Progress)
	}
	if task.SortOrder != 0 {
		t.Fatalf("sort=%v", task.SortOrder)
	}
	// 没有负责人时不应退回到创建人
	item.Fields["后端技术"], item.Fields["前端技术"] = nil, nil
	if got := b.mapRecordToTask(item, newTableMapping()).Assignee; got != "" {
		t.Fatalf("unassigned should stay empty, got %q", got)
	}
}

func TestParseStatusPercent(t *testing.T) {
	for in, want := range map[string]string{"0%": "pending", "100%": "done", "30%": "in_progress", "未开始": "pending"} {
		if got := string(parseStatusFromChinese(in)); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestFetchSeqDynamic(t *testing.T) {
	b := newBitableTestService("http://unused")
	b.cfg.Bitable.FieldMapping.Code = ""
	// 直接复用 FetchTasks 的编号逻辑：mapping.Code 为空时按位置编号
	items := []bitableRecordItem{{RecordID: "recAAAAAA1", Fields: map[string]interface{}{}}, {RecordID: "recAAAAAA2", Fields: map[string]interface{}{}}}
	for i, it := range items {
		task := b.mapRecordToTask(it, b.cfg.Bitable.FieldMapping)
		if !task.CodeHidden || task.Code == "" {
			t.Fatalf("item %d: %+v", i, task)
		}
	}
}
