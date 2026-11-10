package service

import (
	"testing"

	"ibpc-workbench/model"
)

func gt(id, module string, sort float64, seq int) *model.Task {
	return &model.Task{ID: id, BitableRecordID: "rec" + id, SortOrder: sort, SeqNo: seq,
		Fields: map[string]interface{}{"功能菜单": module}}
}

func applied(tasks []*model.Task, changes map[*model.Task]float64) map[string]float64 {
	out := map[string]float64{}
	for _, t := range tasks {
		v := t.SortOrder
		if c, ok := changes[t]; ok {
			v = c
		}
		out[t.ID] = v
	}
	return out
}

func changedIDs(changes map[*model.Task]float64) map[string]bool {
	out := map[string]bool{}
	for t := range changes {
		out[t.ID] = true
	}
	return out
}

// 给定组顺序：组连续、组内保持原先后；未列出的组按当前最小排序追加；空值组最后；只返回值变化的任务
func TestContiguousGroupOrder_GivenOrder(t *testing.T) {
	tasks := []*model.Task{
		gt("a1", "A", 10, 1),
		gt("b1", "B", 20, 2),
		gt("a2", "A", 30, 3),
		gt("e1", "", 5, 4), // 空值组即使排序最小也放最后
		gt("c1", "C", 40, 5),
		gt("b2", "B", 50, 6),
		gt("d1", "D", 35, 7), // 未列出
		gt("a3", "A", 0, 8),  // 组内无排序值 → 组末
	}
	changes := contiguousGroupOrder(tasks, moduleGroupOf(""), []string{"B", "A", "不存在的组", "C"})
	got := applied(tasks, changes)
	want := map[string]float64{
		"b1": 10, "b2": 20,
		"a1": 30, "a2": 40, "a3": 50,
		"c1": 60,
		"d1": 70,
		"e1": 80,
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v (all %v)", k, got[k], v, got)
		}
	}
	// 已是目标值的不回写：再算一次应无变化
	for tk, v := range changes {
		tk.SortOrder = v
	}
	if again := contiguousGroupOrder(tasks, moduleGroupOf(""), []string{"B", "A", "C"}); len(again) != 0 {
		t.Fatalf("second pass should be no-op, got %v", changedIDs(again))
	}
}

// 只回写变化项；不传组顺序时按当前最小排序；显式列出空串时空值组按给定位置
func TestContiguousGroupOrder_OnlyChangedAndEmptyListed(t *testing.T) {
	tasks := []*model.Task{
		gt("a1", "A", 10, 1),
		gt("a2", "A", 20, 2),
		gt("b1", "B", 30, 3),
		gt("a3", "A", 40, 4),
		gt("b2", "B", 50, 5),
	}
	changes := contiguousGroupOrder(tasks, moduleGroupOf(""), nil)
	ids := changedIDs(changes)
	if len(ids) != 2 || !ids["a3"] || !ids["b1"] {
		t.Fatalf("only a3/b1 should change, got %v", ids)
	}
	got := applied(tasks, changes)
	if got["a3"] != 30 || got["b1"] != 40 || got["b2"] != 50 {
		t.Fatalf("got %v", got)
	}

	withEmpty := []*model.Task{gt("x", "X", 10, 1), gt("e", "", 20, 2), gt("y", "Y", 30, 3)}
	got = applied(withEmpty, contiguousGroupOrder(withEmpty, moduleGroupOf(""), []string{"", "Y"}))
	if got["e"] != 10 || got["y"] != 20 || got["x"] != 30 {
		t.Fatalf("explicit empty group position not honored: %v", got)
	}
}

// 新行插到所在功能菜单组末尾（组末与下一条之间），不动其他行；组不存在则整表末尾
func TestPlanMissingSortOrders_InsertAtGroupEnd(t *testing.T) {
	tasks := []*model.Task{
		gt("a1", "A", 10, 1),
		gt("a2", "A", 20, 2),
		gt("b1", "B", 40, 3),
		gt("b2", "B", 50, 4),
		gt("newA", "A", 0, 10),
		gt("newA2", "A", 0, 11),
		gt("newZ", "Z", 0, 12),
	}
	changes, regrouped := planMissingSortOrders(tasks, moduleGroupOf(""))
	if regrouped {
		t.Fatal("should not regroup")
	}
	ids := changedIDs(changes)
	if len(ids) != 3 || !ids["newA"] || !ids["newA2"] || !ids["newZ"] {
		t.Fatalf("only new rows should change, got %v", ids)
	}
	got := applied(tasks, changes)
	// A 组末=20、下一条=40：先 30，再 (30+40)/2=35；新组 Z 排到整表末尾 60
	if got["newA"] != 30 || got["newA2"] != 35 || got["newZ"] != 60 {
		t.Fatalf("got %v", got)
	}
}

// 组末与下一条之间放不下：整表按「组连续 + 组内原顺序」规整，只回写变化项，新行在组末
func TestPlanMissingSortOrders_RegroupWhenNoGap(t *testing.T) {
	tasks := []*model.Task{
		gt("a1", "A", 10, 1),
		gt("a2", "A", 11, 2),
		gt("b1", "B", 12, 3),
		gt("b2", "B", 30, 4),
		gt("newA", "A", 0, 9),
	}
	changes, regrouped := planMissingSortOrders(tasks, moduleGroupOf(""))
	if !regrouped {
		t.Fatal("expected regroup")
	}
	got := applied(tasks, changes)
	want := map[string]float64{"a1": 10, "a2": 20, "newA": 30, "b1": 40, "b2": 50}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v (all %v)", k, got[k], v, got)
		}
	}
	if changedIDs(changes)["a1"] {
		t.Fatal("unchanged a1 should not be written back")
	}
}

// 页面分组取值口径：文本段数组、人员对象、多值连接
func TestFieldDisplayText(t *testing.T) {
	cases := []struct {
		in   interface{}
		want string
	}{
		{"  我的蓝筹（PC） ", "  我的蓝筹（PC） "},
		{[]interface{}{map[string]interface{}{"text": "我的", "type": "text"}}, "我的"},
		{[]interface{}{map[string]interface{}{"name": "张三"}, map[string]interface{}{"name": "李四"}}, "张三, 李四"},
		{nil, ""},
	}
	for _, c := range cases {
		if got := fieldDisplayText(c.in); got != c.want {
			t.Fatalf("fieldDisplayText(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// 服务方法（mock）：按组顺序重排并写本地
func TestReorderTaskGroups_Mock(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.ReplaceTasks([]*model.Task{
		gt("a1", "A", 10, 1), gt("b1", "B", 20, 2), gt("a2", "A", 30, 3),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReorderTaskGroups([]string{"B", "A"}); err != nil {
		t.Fatal(err)
	}
	m := map[string]float64{}
	for _, x := range store.GetAllTasks() {
		m[x.ID] = x.SortOrder
	}
	if m["b1"] != 10 || m["a1"] != 20 || m["a2"] != 30 {
		t.Fatalf("got %v", m)
	}
}
