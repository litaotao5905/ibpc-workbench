package service

import (
	"log"
	"sync"
	"time"

	"ibpc-workbench/model"
)

// 拖动排序的回写队列：页面拖动只需要本地立刻生效，多维表格「排序」字段由后台合并（去抖）后批量回写，
// 接口不再等飞书（原先要连续请求 3~4 次飞书，耗时 5~10 秒）。
// 回写失败会按 1s/3s/10s 重试；仍失败只记日志，本地保持新顺序，下次同步会按多维表格的值为准。
// 回写还没落到多维表格期间若恰好发生一次全量同步，同步结果里这些记录的排序值用队列里的新值覆盖，避免顺序跳回去。
type sortWriteback struct {
	mu       sync.Mutex
	field    string
	pending  map[string]float64 // 等待回写：record_id → 排序值
	inflight map[string]float64 // 正在回写
	running  bool
	debounce time.Duration
}

const sortWritebackDebounce = 300 * time.Millisecond

var sortWritebackBackoff = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}

func (s *WorkbenchService) swb() *sortWriteback {
	s.sortWBInitOnce.Do(func() { s.sortWB = &sortWriteback{debounce: sortWritebackDebounce} })
	return s.sortWB
}

// queueSortWriteback 把一批「record_id → 排序值」放进回写队列（同一记录后到的值覆盖先到的）。
func (s *WorkbenchService) queueSortWriteback(field string, values map[string]float64) {
	if len(values) == 0 {
		return
	}
	w := s.swb()
	w.mu.Lock()
	if w.pending == nil {
		w.pending = map[string]float64{}
	}
	w.field = field
	for id, v := range values {
		w.pending[id] = v
	}
	start := !w.running
	w.running = true
	w.mu.Unlock()
	if start {
		go s.runSortWriteback()
	}
}

func (s *WorkbenchService) runSortWriteback() {
	w := s.swb()
	for {
		time.Sleep(w.debounce)
		w.mu.Lock()
		if len(w.pending) == 0 {
			w.running = false
			w.mu.Unlock()
			return
		}
		batch := w.pending
		field := w.field
		w.pending = map[string]float64{}
		w.inflight = batch
		w.mu.Unlock()

		var err error
		for attempt := 0; ; attempt++ {
			err = s.writeSortBatch(field, batch)
			if err == nil || attempt >= len(sortWritebackBackoff) {
				break
			}
			time.Sleep(sortWritebackBackoff[attempt])
		}
		if err != nil {
			log.Printf("⚠️ 拖动排序回写多维表格失败（%d 条，本地已按新顺序显示，下次同步以多维表格为准）: %v", len(batch), err)
		}
		w.mu.Lock()
		w.inflight = nil
		w.mu.Unlock()
	}
}

func (s *WorkbenchService) writeSortBatch(field string, batch map[string]float64) error {
	if s.sortWriteFn != nil {
		return s.sortWriteFn(field, batch)
	}
	var err error
	s.WithActor(model.SeedAdminOpenID, func() {
		err = s.bitableService.UpdateRecordsNumber(field, batch)
	})
	return err
}

// applyPendingSortOrders 用回写队列里还没落到多维表格的排序值覆盖刚拉回来的任务（全量同步时调用）。
func (s *WorkbenchService) applyPendingSortOrders(tasks []*model.Task) {
	w := s.swb()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) == 0 && len(w.inflight) == 0 {
		return
	}
	for _, t := range tasks {
		if t == nil || t.BitableRecordID == "" {
			continue
		}
		if v, ok := w.pending[t.BitableRecordID]; ok {
			t.SortOrder = v
		} else if v, ok := w.inflight[t.BitableRecordID]; ok {
			t.SortOrder = v
		}
	}
}
