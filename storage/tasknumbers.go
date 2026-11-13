package storage

import (
	"fmt"
	"sort"
	"strings"

	"ibpc-workbench/model"
)

// FormatTaskCode 工作台编号的显示格式
func FormatTaskCode(n int) string { return fmt.Sprintf("DEV-%03d", n) }

// assignTaskNumbersLocked 按工作台自维护的映射给多维表格任务写编号（原地修改 tasks 的 Code）。调用方须持有写锁。
//   - 已有映射：沿用；
//   - 新记录：优先沿用多维表格原「序号」（与旧显示一致），被占用或没有则取当前最大号 +1；
//   - 映射只增不删，删除的记录不回收编号。
//
// 不是多维表格来的任务（没有 record_id，如演示数据）保持原编号。
func (s *Store) assignTaskNumbersLocked(tasks []*model.Task) {
	if s.data.TaskNumbers == nil {
		s.data.TaskNumbers = map[string]int{}
	}
	used := make(map[int]string, len(s.data.TaskNumbers))
	maxNo := 0
	for rid, n := range s.data.TaskNumbers {
		used[n] = rid
		if n > maxNo {
			maxNo = n
		}
	}
	var fresh []*model.Task
	for _, t := range tasks {
		if t == nil {
			continue
		}
		rid := strings.TrimSpace(t.BitableRecordID)
		if rid == "" || t.CodeHidden {
			continue
		}
		if _, ok := s.data.TaskNumbers[rid]; !ok {
			fresh = append(fresh, t)
		}
	}
	// 新记录按原序号、再按 record_id 排，保证分配结果稳定
	sort.SliceStable(fresh, func(i, j int) bool {
		a, b := fresh[i], fresh[j]
		if (a.SeqNo > 0) != (b.SeqNo > 0) {
			return a.SeqNo > 0
		}
		if a.SeqNo != b.SeqNo {
			return a.SeqNo < b.SeqNo
		}
		return a.BitableRecordID < b.BitableRecordID
	})
	// 先让原序号未被占用的记录拿回原号，再给其余记录排号
	var rest []*model.Task
	for _, t := range fresh {
		if t.SeqNo > 0 {
			if _, taken := used[t.SeqNo]; !taken {
				s.data.TaskNumbers[t.BitableRecordID] = t.SeqNo
				used[t.SeqNo] = t.BitableRecordID
				if t.SeqNo > maxNo {
					maxNo = t.SeqNo
				}
				continue
			}
		}
		rest = append(rest, t)
	}
	for _, t := range rest {
		maxNo++
		s.data.TaskNumbers[t.BitableRecordID] = maxNo
		used[maxNo] = t.BitableRecordID
	}
	for _, t := range tasks {
		if t == nil || t.CodeHidden {
			continue
		}
		if n, ok := s.data.TaskNumbers[strings.TrimSpace(t.BitableRecordID)]; ok {
			t.Code = FormatTaskCode(n)
		}
	}
}

// SetTaskSortOrders 更新任务显示顺序（taskID → 排序值）并落盘；不存在的任务忽略
func (s *Store) SetTaskSortOrders(values map[string]float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := make(map[string]*model.Task)
	for id, v := range values {
		if t, ok := s.data.Tasks[id]; ok && t.SortOrder != v {
			previous[id] = t
			cp := cloneTask(t)
			cp.SortOrder = v
			s.data.Tasks[id] = cp
		}
	}
	if len(previous) == 0 {
		return nil
	}
	if err := s.save(); err != nil {
		for id, t := range previous {
			s.data.Tasks[id] = t
		}
		return err
	}
	return nil
}
