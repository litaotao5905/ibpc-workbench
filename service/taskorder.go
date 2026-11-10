package service

import (
	"errors"
	"fmt"
	"log"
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

// fillMissingSortOrders 给「排序」为空的任务补值：排到整张清单末尾（按原序号先后），并回写多维表格。
// 页面按所选字段分组、组内按「排序」排，排到末尾即落在所在分组末尾。
// 回写失败只记日志，本地仍按补的值显示，下次同步再试。
func (s *WorkbenchService) fillMissingSortOrders(tasks []*model.Task, fieldName string) {
	dropDanglingParents(tasks)
	var maxSort float64
	var missing []*model.Task
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if t.SortOrder > 0 {
			if t.SortOrder > maxSort {
				maxSort = t.SortOrder
			}
		} else if t.BitableRecordID != "" {
			missing = append(missing, t)
		}
	}
	if len(missing) == 0 {
		return
	}
	sort.SliceStable(missing, func(i, j int) bool {
		if missing[i].SeqNo != missing[j].SeqNo {
			return missing[i].SeqNo < missing[j].SeqNo
		}
		return missing[i].BitableRecordID < missing[j].BitableRecordID
	})
	values := make(map[string]float64, len(missing))
	for _, t := range missing {
		next := float64(int(maxSort/sortStep)+1) * sortStep
		maxSort = next
		t.SortOrder = next
		values[t.BitableRecordID] = next
	}
	if err := s.bitableService.UpdateRecordsNumber(sortFieldName(fieldName), values); err != nil {
		log.Printf("⚠️ 新增开发项的排序回写多维表格失败（本地已按末尾显示，下次同步重试）: %v", err)
		return
	}
	log.Printf("↕️ 已为 %d 条新增开发项补排序并回写多维表格", len(values))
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
