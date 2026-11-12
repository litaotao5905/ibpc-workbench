package service

import (
	"errors"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestConvertCellValue(t *testing.T) {
	num := model.BitableField{FieldName: "工时", Type: 2}
	if l, r, err := convertCellValue(num, " 3.5 "); err != nil || l != 3.5 || r != 3.5 {
		t.Fatalf("number: %v %v %v", l, r, err)
	}
	if _, _, err := convertCellValue(num, "abc"); err == nil {
		t.Fatal("非数字应报错")
	}
	if l, r, err := convertCellValue(num, ""); err != nil || l != nil || r != nil {
		t.Fatal("空串应清空")
	}
	date := model.BitableField{FieldName: "开始", Type: 5}
	l, _, err := convertCellValue(date, "2026-11-12")
	if err != nil || l.(int64) != 1794412800000 { // 2026-11-12 00:00 +08:00
		t.Fatalf("date: %v %v", l, err)
	}
	if _, _, err := convertCellValue(date, "11/12"); err == nil {
		t.Fatal("日期格式错误应报错")
	}
	sel := model.BitableField{FieldName: "优先级", Type: 3, Options: []string{"P0", "P1"}}
	if l, _, err := convertCellValue(sel, "P1"); err != nil || l != "P1" {
		t.Fatal("已有选项应通过")
	}
	if _, _, err := convertCellValue(sel, "P9"); err == nil {
		t.Fatal("不存在的选项不得新增")
	}
	if _, _, err := convertCellValue(model.BitableField{FieldName: "人员", Type: 11}, "x"); !errors.Is(err, ErrCellNotEditable) {
		t.Fatal("人员字段不支持编辑")
	}
}

func TestCanEditTask(t *testing.T) {
	task := &model.Task{Assignee: "张三, 李四", AssigneeID: "ou_a"}
	if !canEditTask(Actor{OpenID: "x"}, true, task) {
		t.Fatal("管理员应可改")
	}
	if !canEditTask(Actor{OpenID: "ou_a"}, false, task) || !canEditTask(Actor{Name: "李四"}, false, task) {
		t.Fatal("负责人应可改")
	}
	if canEditTask(Actor{OpenID: "ou_z", Name: "王五"}, false, task) {
		t.Fatal("非负责人不可改")
	}
}

// 编辑 → 回写失败保持 failed 且同步不覆盖 → 重试成功
func TestEditTaskCellFailThenRetry(t *testing.T) {
	old := cellWriteBackoff
	cellWriteBackoff = nil
	defer func() { cellWriteBackoff = old }()

	svc, store := newMockService(t)
	if err := store.ReplaceTasks([]*model.Task{{ID: "a", BitableRecordID: "recA", Assignee: "李涛涛", Fields: map[string]interface{}{"工时": 1.0}}}); err != nil {
		t.Fatal(err)
	}
	svc.fieldsFn = func() []model.BitableField { return []model.BitableField{{FieldName: "工时", Type: 2}} }
	if err := store.SaveListColumnsConfig([]string{"工时"}, []string{"工时"}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	fail := true
	var wrote []interface{}
	svc.cellWriteFn = func(rec, field string, v interface{}) error {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return errors.New("boom")
		}
		wrote = append(wrote, v)
		return nil
	}
	admin := Actor{OpenID: "ou_admin"}
	if _, err := svc.EditTaskCell(Actor{OpenID: "ou_z", Name: "王五"}, false, "a", "工时", "2"); !errors.Is(err, ErrCellForbidden) {
		t.Fatalf("非负责人应被拒: %v", err)
	}
	if _, err := svc.EditTaskCell(admin, true, "a", "不存在", "2"); !errors.Is(err, ErrCellNotEditable) {
		t.Fatalf("未配置的列应被拒: %v", err)
	}
	updated, err := svc.EditTaskCell(admin, true, "a", "工时", "2")
	if err != nil || updated.Fields["工时"] != 2.0 {
		t.Fatalf("本地应立即生效: %v %v", updated, err)
	}
	waitState := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st := svc.CellSyncStates()["a"]; len(st) == 1 && st[0].State == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("状态未到 %s: %+v", want, svc.CellSyncStates())
	}
	waitState(CellFailed)
	// 同步拉回旧值时，失败项以本地为准
	remote := []*model.Task{{BitableRecordID: "recA", Fields: map[string]interface{}{"工时": 1.0}}}
	svc.applyPendingCells(remote)
	if remote[0].Fields["工时"] != 2.0 {
		t.Fatalf("失败项不应被旧值覆盖: %v", remote[0].Fields["工时"])
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if n, err := svc.RetryTaskCells(admin, true, "a", ""); err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	waitState(CellOK)
	mu.Lock()
	if len(wrote) != 1 || wrote[0] != 2.0 {
		t.Fatalf("重试应写入新值: %v", wrote)
	}
	mu.Unlock()
	// 成功后不再覆盖（以多维表格为准）
	remote2 := []*model.Task{{BitableRecordID: "recA", Fields: map[string]interface{}{"工时": 5.0}}}
	svc.applyPendingCells(remote2)
	if remote2[0].Fields["工时"] != 5.0 {
		t.Fatal("成功项应以多维表格为准")
	}
}

func TestSaveListColumnsConfigFiltersEditable(t *testing.T) {
	svc, store := newMockService(t)
	_ = store
	svc.fieldsFn = func() []model.BitableField {
		return []model.BitableField{{FieldName: "工时", Type: 2}, {FieldName: "责任人", Type: 11}, {FieldName: "开发状态", Type: 3}, {FieldName: "备注", Type: 1}}
	}
	cols, ed, err := svc.SaveListColumnsConfig([]string{"工时", "责任人", "开发状态"}, []string{"工时", "责任人", "开发状态", "备注"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 3 || len(ed) != 1 || ed[0] != "工时" {
		t.Fatalf("可编辑应只留 工时: %v %v", cols, ed)
	}
}
