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

// ErrReorderStale 页面提交的同组列表与当前数据不一致（期间有增删或父项变化）
var ErrReorderStale = errors.New("开发清单已变化，请刷新后再调整顺序")

func sortFieldName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "排序"
	}
	return strings.TrimSpace(name)
}

// fillMissingSortOrders 给「排序」为空的任务补值：排到同一父项分组末尾（按原序号先后），并回写多维表格。
// 回写失败只记日志，本地仍按补的值显示，下次同步再试。
func (s *WorkbenchService) fillMissingSortOrders(tasks []*model.Task, fieldName string) {
	dropDanglingParents(tasks)
	maxByParent := map[string]float64{}
	var missing []*model.Task
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if t.SortOrder > 0 {
			if t.SortOrder > maxByParent[t.ParentRecordID] {
				maxByParent[t.ParentRecordID] = t.SortOrder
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
		next := float64(int(maxByParent[t.ParentRecordID]/sortStep)+1) * sortStep
		maxByParent[t.ParentRecordID] = next
		t.SortOrder = next
		values[t.BitableRecordID] = next
	}
	if err := s.bitableService.UpdateRecordsNumber(sortFieldName(fieldName), values); err != nil {
		log.Printf("⚠️ 新增开发项的排序回写多维表格失败（本地已按末尾显示，下次同步重试）: %v", err)
		return
	}
	log.Printf("↕️ 已为 %d 条新增开发项补排序并回写多维表格", len(values))
}

// ReorderTasks 调整同一父项下开发项的显示顺序（全员共用一份），并回写多维表格「排序」字段。
// parentRecordID 为空表示一级；orderedTaskIDs 必须正好是该分组的全部任务。
// 在线模式先回写多维表格、成功后再改本地；离线 / mock 只改本地。
func (s *WorkbenchService) ReorderTasks(parentRecordID string, orderedTaskIDs []string) error {
	parentRecordID = strings.TrimSpace(parentRecordID)
	all := s.store.GetAllTasks()
	byID := make(map[string]*model.Task, len(all))
	records := make(map[string]bool, len(all))
	for _, t := range all {
		if t.BitableRecordID != "" {
			records[t.BitableRecordID] = true
		}
	}
	group := map[string]bool{}
	for _, t := range all {
		byID[t.ID] = t
		if parentOf(t, records) == parentRecordID {
			group[t.ID] = true
		}
	}
	if len(orderedTaskIDs) != len(group) {
		return ErrReorderStale
	}
	seen := map[string]bool{}
	for _, id := range orderedTaskIDs {
		if !group[id] || seen[id] {
			return ErrReorderStale
		}
		seen[id] = true
	}

	local := map[string]float64{}
	remote := map[string]float64{}
	for i, id := range orderedTaskIDs {
		v := float64((i + 1) * sortStep)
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

// parentOf 任务所属分组：父记录不在清单里时按一级处理（与页面树形展示一致）
func parentOf(t *model.Task, records map[string]bool) string {
	if t.ParentRecordID != "" && records[t.ParentRecordID] {
		return t.ParentRecordID
	}
	return ""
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
