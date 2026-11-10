package service

import (
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"

	"ibpc-workbench/model"
)

// sortStep 排序值间隔：拖动后同一分组按 10、20、30… 重排
const sortStep = 10

// ErrReorderStale 页面提交的任务在当前数据里找不到或重复（期间有增删）
var ErrReorderStale = errors.New("开发清单已变化，请刷新后再调整顺序")

func sortFieldName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "排序"
	}
	return strings.TrimSpace(name)
}

// fillMissingSortOrders 给「排序」为空的任务补值：插到其功能菜单组的末尾（组里还没有排序值、或组不存在时排到整张清单末尾，
// 多条按原序号先后），并回写多维表格。组末与下一条之间放不下新值时，对全表按「组连续 + 组内原顺序」规整重排（10 步长），
// 只回写值有变化的记录，保证同步后功能菜单组始终是「排序」里连续的一段。
// 回写失败只记日志，本地仍按补的值显示，下次同步再试。
func (s *WorkbenchService) fillMissingSortOrders(tasks []*model.Task, sortField, moduleField string) {
	dropDanglingParents(tasks)
	groupOf := moduleGroupOf(moduleField)
	changes, regrouped := planMissingSortOrders(tasks, groupOf)
	if len(changes) == 0 {
		return
	}
	values := make(map[string]float64, len(changes))
	for t, v := range changes {
		t.SortOrder = v
		if t.BitableRecordID != "" {
			values[t.BitableRecordID] = v
		}
	}
	if len(values) == 0 {
		return
	}
	if err := s.bitableService.UpdateRecordsNumber(sortFieldName(sortField), values); err != nil {
		log.Printf("⚠️ 开发项排序回写多维表格失败（本地已按新顺序显示，下次同步重试）: %v", err)
		return
	}
	if regrouped {
		log.Printf("↕️ 新增开发项所在功能菜单组末尾放不下，已按功能菜单规整全表排序并回写 %d 条", len(values))
	} else {
		log.Printf("↕️ 已为 %d 条新增开发项补排序（插到所在功能菜单组末尾）并回写多维表格", len(values))
	}
}

// moduleFieldName 功能菜单字段名（field_mapping.module），未配置时为「功能菜单」
func moduleFieldName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "功能菜单"
	}
	return strings.TrimSpace(name)
}

// moduleGroupOf 返回按功能菜单分组的取值函数，与页面分组取值一致：取多维表格原生字段值的文字（多值用「, 」连接），去首尾空白
func moduleGroupOf(moduleField string) func(*model.Task) string {
	name := moduleFieldName(moduleField)
	return func(t *model.Task) string {
		if t == nil || t.Fields == nil {
			return ""
		}
		return strings.TrimSpace(fieldDisplayText(t.Fields[name]))
	}
}

// fieldDisplayText 多维表格字段值转文字，口径同前端 formatFieldValue（空值返回空串）
func fieldDisplayText(v interface{}) string {
	itemText := func(item interface{}) string {
		switch x := item.(type) {
		case nil:
			return ""
		case string:
			return x
		case map[string]interface{}:
			if s, ok := x["text"].(string); ok && s != "" {
				return s
			}
			if s, ok := x["name"].(string); ok && s != "" {
				return s
			}
			if arr, ok := x["text_arr"].([]interface{}); ok {
				var parts []string
				for _, a := range arr {
					if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
						parts = append(parts, s)
					}
				}
				return strings.Join(parts, ", ")
			}
			return ""
		default:
			return fmt.Sprint(x)
		}
	}
	switch x := v.(type) {
	case nil:
		return ""
	case []interface{}:
		var parts []string
		for _, item := range x {
			if s := itemText(item); strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return itemText(x)
	}
}

// lessTaskOrder 显示顺序：有排序值的在前、按排序值升序；其次按原序号、内部 ID（与页面 compareTaskSeq 一致）
func lessTaskOrder(a, b *model.Task) bool {
	if (a.SortOrder > 0) != (b.SortOrder > 0) {
		return a.SortOrder > 0
	}
	if a.SortOrder != b.SortOrder {
		return a.SortOrder < b.SortOrder
	}
	sa, sb := seqOrMax(a.SeqNo), seqOrMax(b.SeqNo)
	if sa != sb {
		return sa < sb
	}
	return a.ID < b.ID
}

func seqOrMax(n int) int {
	if n <= 0 {
		return int(^uint(0) >> 1)
	}
	return n
}

// contiguousGroupOrder 按「组连续 + 组内原顺序」计算全表新排序值（10、20、30…），只返回值有变化的任务（任务 → 新值）。
// 组的先后：groupOrder 里列出的组按给定顺序；未列出的组按组内最靠前的任务（即当前最小排序值）追加在后；
// 空值组（""）放最后，除非 groupOrder 显式列出了空串。组内保持现有显示顺序（排序值为空的排在组末，按原序号）。
func contiguousGroupOrder(tasks []*model.Task, groupOf func(*model.Task) string, groupOrder []string) map[*model.Task]float64 {
	list := make([]*model.Task, 0, len(tasks))
	for _, t := range tasks {
		if t != nil {
			list = append(list, t)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return lessTaskOrder(list[i], list[j]) })

	members := map[string][]*model.Task{}
	var appearance []string
	for _, t := range list {
		k := groupOf(t)
		if _, ok := members[k]; !ok {
			appearance = append(appearance, k)
		}
		members[k] = append(members[k], t)
	}

	var order []string
	placed := map[string]bool{}
	emptyListed := false
	for _, k := range groupOrder {
		if k == "" {
			emptyListed = true
		}
		if placed[k] || members[k] == nil {
			continue
		}
		placed[k] = true
		order = append(order, k)
	}
	for _, k := range appearance {
		if placed[k] || (k == "" && !emptyListed) {
			continue
		}
		placed[k] = true
		order = append(order, k)
	}
	if !placed[""] && members[""] != nil {
		order = append(order, "")
	}

	changes := map[*model.Task]float64{}
	next := float64(0)
	for _, k := range order {
		for _, t := range members[k] {
			next += sortStep
			if t.SortOrder != next {
				changes[t] = next
			}
		}
	}
	return changes
}

// planMissingSortOrders 计算「排序」为空（且有多维表格记录）的任务应补的值：依次插到所在组末尾
// （组末值之后、下一条排序值之前；组里还没有值时排到整表末尾）。任何一条放不下时改为整表规整，regrouped=true。
// 返回任务 → 新值（只含有变化的任务），不修改传入的任务。
func planMissingSortOrders(tasks []*model.Task, groupOf func(*model.Task) string) (changes map[*model.Task]float64, regrouped bool) {
	cur := make(map[*model.Task]float64, len(tasks))
	var missing []*model.Task
	for _, t := range tasks {
		if t == nil {
			continue
		}
		cur[t] = t.SortOrder
		if t.SortOrder <= 0 && t.BitableRecordID != "" {
			missing = append(missing, t)
		}
	}
	if len(missing) == 0 {
		return nil, false
	}
	sort.SliceStable(missing, func(i, j int) bool {
		if missing[i].SeqNo != missing[j].SeqNo {
			return missing[i].SeqNo < missing[j].SeqNo
		}
		return missing[i].BitableRecordID < missing[j].BitableRecordID
	})
	changes = map[*model.Task]float64{}
	for _, m := range missing {
		g := groupOf(m)
		var groupMax, tableMax float64
		for t, v := range cur {
			if v <= 0 {
				continue
			}
			if v > tableMax {
				tableMax = v
			}
			if t != m && groupOf(t) == g && v > groupMax {
				groupMax = v
			}
		}
		endOfTable := float64(int(tableMax/sortStep)+1) * sortStep
		v := endOfTable
		if groupMax > 0 {
			nextVal := 0.0
			for _, x := range cur {
				if x > groupMax && (nextVal == 0 || x < nextVal) {
					nextVal = x
				}
			}
			if nextVal > 0 {
				v = float64(int(groupMax/sortStep)+1) * sortStep
				if v >= nextVal {
					v = math.Floor((groupMax + nextVal) / 2)
					if v <= groupMax || v >= nextVal {
						return contiguousGroupOrder(tasks, groupOf, nil), true
					}
				}
			}
		}
		cur[m] = v
		changes[m] = v
	}
	return changes, false
}

// ReorderTaskGroups 按给定的功能菜单组顺序把全部开发项重排成 10、20、30…（组连续、组内保持现有先后），
// 只把值有变化的记录回写多维表格「排序」。未列出的组按当前最小排序追加在后，空值组（""）最后。
// 在线模式先回写多维表格、成功后再改本地；离线 / mock 只改本地。
func (s *WorkbenchService) ReorderTaskGroups(groups []string) error {
	snap := s.cfg.Snapshot()
	all := s.store.GetAllTasks()
	changes := contiguousGroupOrder(all, moduleGroupOf(snap.Bitable.FieldMapping.Module), groups)
	if len(changes) == 0 {
		return nil
	}
	local := make(map[string]float64, len(changes))
	remote := map[string]float64{}
	for t, v := range changes {
		local[t.ID] = v
		if t.BitableRecordID != "" {
			remote[t.BitableRecordID] = v
		}
	}
	if !isOffline(&snap) && len(remote) > 0 {
		if err := s.bitableService.UpdateRecordsNumber(sortFieldName(snap.Bitable.FieldMapping.Sort), remote); err != nil {
			return fmt.Errorf("回写多维表格排序失败，顺序未改动: %w", err)
		}
	}
	return s.store.SetTaskSortOrders(local)
}

// ReorderTasks 调整一组开发项的相对顺序（全员共用一份），并回写多维表格「排序」字段。
// orderedTaskIDs 是页面上同一分组内、拖动后的可见顺序：把这些任务现有的排序值从小到大
// 依次分给新顺序，其他任务的排序值不动，因此按任何字段分组、或带筛选时拖动都不会打乱别处。
// 现有值有缺失或重复时，在不越过下一个值的前提下顺延补齐。
// 在线模式先回写多维表格、成功后再改本地；离线 / mock 只改本地。
func (s *WorkbenchService) ReorderTasks(orderedTaskIDs []string) error {
	if len(orderedTaskIDs) < 2 {
		return nil
	}
	all := s.store.GetAllTasks()
	byID := make(map[string]*model.Task, len(all))
	used := make(map[float64]bool, len(all))
	var maxSort float64
	for _, t := range all {
		byID[t.ID] = t
		if t.SortOrder > 0 {
			used[t.SortOrder] = true
			if t.SortOrder > maxSort {
				maxSort = t.SortOrder
			}
		}
	}
	seen := map[string]bool{}
	slots := make([]float64, 0, len(orderedTaskIDs))
	for _, id := range orderedTaskIDs {
		t, ok := byID[id]
		if !ok || seen[id] {
			return ErrReorderStale
		}
		seen[id] = true
		slots = append(slots, t.SortOrder)
	}
	sort.Float64s(slots)
	// 修补缺失(0)与重复：缺失的排到清单末尾之后；重复的往后挪到一个没人用的值
	for i := range slots {
		if slots[i] <= 0 {
			maxSort = float64(int(maxSort/sortStep)+1) * sortStep
			slots[i] = maxSort
			used[maxSort] = true
		}
	}
	sort.Float64s(slots)
	for i := 1; i < len(slots); i++ {
		if slots[i] <= slots[i-1] {
			v := slots[i-1] + 1
			for used[v] {
				v++
			}
			slots[i] = v
			used[v] = true
		}
	}
	sort.Float64s(slots)

	local := map[string]float64{}
	remote := map[string]float64{}
	for i, id := range orderedTaskIDs {
		v := slots[i]
		t := byID[id]
		if t.SortOrder == v {
			continue
		}
		local[id] = v
		if t.BitableRecordID != "" {
			remote[t.BitableRecordID] = v
		}
	}
	if len(local) == 0 {
		return nil
	}

	snap := s.cfg.Snapshot()
	if !isOffline(&snap) && len(remote) > 0 {
		if err := s.bitableService.UpdateRecordsNumber(sortFieldName(snap.Bitable.FieldMapping.Sort), remote); err != nil {
			return fmt.Errorf("回写多维表格排序失败，顺序未改动: %w", err)
		}
	}
	return s.store.SetTaskSortOrders(local)
}

// dropDanglingParents 父记录已不在清单里（被删除的父行，飞书关联字段仍残留其 record_id）时按一级处理，
// 与页面树形展示、拖动分组保持一致，避免把这类行当成另一个分组。
func dropDanglingParents(tasks []*model.Task) {
	records := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		if t != nil && t.BitableRecordID != "" {
			records[t.BitableRecordID] = true
		}
	}
	for _, t := range tasks {
		if t != nil && t.ParentRecordID != "" && !records[t.ParentRecordID] {
			t.ParentRecordID = ""
		}
	}
}
