package service

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

// 开发清单列表的单元格编辑：管理员在「列显示」里把某些字段设为可编辑，设为可编辑=修改后同步回写多维表格（二者绑定）。
// 本地先生效，后台排队回写；回写失败按 1s/3s/10s 重试，仍失败则保持「失败」状态，值保留在工作台，
// 同步多维表格时不会被旧值覆盖，用户可在列表行尾的同步图标上点击重试。
var (
	ErrCellNotEditable = errors.New("该字段未设为可编辑")
	ErrCellForbidden   = errors.New("只能修改自己负责的开发项（管理员不受限）")

	cellWriteBackoff = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}
	cellTZ           = time.FixedZone("CST", 8*3600)
)

const (
	CellQueued  = "queued"
	CellSyncing = "syncing"
	CellOK      = "ok"
	CellFailed  = "failed"
)

type cellEntry struct {
	taskID   string
	recordID string
	field    string
	local    interface{} // 本地展示值（nil=清空）
	remote   interface{} // 回写值（nil=清空）
	state    string
	msg      string
	at       time.Time
	gen      int
}

// CellSyncItem 某个任务某个字段当前的回写状态（给页面画同步图标）
type CellSyncItem struct {
	Field string    `json:"field"`
	State string    `json:"state"`
	Msg   string    `json:"msg,omitempty"`
	At    time.Time `json:"at"`
}

// editableFieldType 字段类型是否允许在列表里编辑：文本 / 数字 / 单选 / 日期；排除状态、排序、编号字段
func editableFieldType(f model.BitableField, snap *config.AppConfig) bool {
	name := f.FieldName
	fm := snap.Bitable.FieldMapping
	if name == "" || name == fm.Status || name == sortFieldName(fm.Sort) || name == fm.Code {
		return false
	}
	switch cellKind(f) {
	case "text", "number", "select", "date":
		return true
	}
	return false
}

func cellKind(f model.BitableField) string {
	switch f.Type {
	case 1:
		return "text"
	case 2:
		return "number"
	case 3:
		return "select"
	case 5:
		return "date"
	}
	switch f.UIType {
	case "Text":
		return "text"
	case "Number":
		return "number"
	case "SingleSelect":
		return "select"
	case "DateTime":
		return "date"
	}
	return ""
}

// convertCellValue 把页面传来的字符串转成本地值与回写值；空串=清空（文本清空为空字符串）
func convertCellValue(f model.BitableField, raw string) (local, remote interface{}, err error) {
	switch cellKind(f) {
	case "text":
		return raw, raw, nil
	case "number":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		n, e := strconv.ParseFloat(raw, 64)
		if e != nil {
			return nil, nil, fmt.Errorf("【%s】需要填写数字", f.FieldName)
		}
		return n, n, nil
	case "date":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		t, e := time.ParseInLocation("2006-01-02", raw, cellTZ)
		if e != nil {
			return nil, nil, fmt.Errorf("【%s】日期格式应为 YYYY-MM-DD", f.FieldName)
		}
		ms := t.UnixMilli()
		return ms, ms, nil
	case "select":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		for _, o := range f.Options {
			if o == raw {
				return raw, raw, nil
			}
		}
		return nil, nil, fmt.Errorf("【%s】没有「%s」这个选项（工作台不会新增选项）", f.FieldName, raw)
	}
	return nil, nil, ErrCellNotEditable
}

// canEditTask 管理员可改所有开发项；其他人只能改自己负责的
func canEditTask(actor Actor, isAdmin bool, t *model.Task) bool {
	if isAdmin {
		return true
	}
	if actor.OpenID != "" && (t.AssigneeID == actor.OpenID) {
		return true
	}
	if actor.OpenID != "" {
		for _, u := range t.AssigneeUsers {
			if u.OpenID == actor.OpenID {
				return true
			}
		}
	}
	return actor.Name != "" && strings.Contains(t.Assignee, actor.Name)
}

func cellKey(taskID, field string) string { return taskID + "\x00" + field }

func containsName(list []string, name string) bool {
	for _, x := range list {
		if x == name {
			return true
		}
	}
	return false
}

// EditTaskCell 修改一个可编辑单元格：本地立即生效，回写多维表格在后台排队。返回更新后的任务。
func (s *WorkbenchService) EditTaskCell(actor Actor, isAdmin bool, taskID, field, raw string) (*model.Task, error) {
	field = strings.TrimSpace(field)
	if !containsName(s.store.GetListColumnsEditable(), field) {
		return nil, ErrCellNotEditable
	}
	task := s.store.GetTaskByID(taskID)
	if task == nil {
		return nil, fmt.Errorf("任务不存在: %s", taskID)
	}
	if !canEditTask(actor, isAdmin, task) {
		return nil, ErrCellForbidden
	}
	var meta *model.BitableField
	for _, f := range s.bitableFields() {
		if f.FieldName == field {
			ff := f
			meta = &ff
			break
		}
	}
	snap := s.cfg.Snapshot()
	if meta == nil || !editableFieldType(*meta, &snap) {
		return nil, ErrCellNotEditable
	}
	local, remote, err := convertCellValue(*meta, raw)
	if err != nil {
		return nil, err
	}
	if task.BitableRecordID == "" && !bitableOffline(&snap) {
		return nil, fmt.Errorf("任务 %s 未关联多维表格记录，无法回写", task.Code)
	}
	fm := snap.Bitable.FieldMapping
	updated, err := s.store.SetTaskField(taskID, field, local, func(t *model.Task) {
		if s.bitableService != nil {
			s.bitableService.RefreshNormalized(t, fm)
		}
	})
	if err != nil {
		return nil, err
	}

	key := cellKey(taskID, field)
	s.cellMu.Lock()
	if s.cells == nil {
		s.cells = map[string]*cellEntry{}
	}
	e := s.cells[key]
	if e == nil {
		e = &cellEntry{taskID: taskID, field: field}
		s.cells[key] = e
	}
	e.recordID = task.BitableRecordID
	e.local, e.remote = local, remote
	e.state, e.msg, e.at = CellQueued, "", time.Now()
	e.gen++
	gen := e.gen
	s.cellMu.Unlock()

	go s.runCellWrite(key, gen)
	return updated, nil
}

// RetryTaskCells 对某个开发项里回写失败的单元格重新排队（field 为空=全部失败项）；返回重试条数
func (s *WorkbenchService) RetryTaskCells(actor Actor, isAdmin bool, taskID, field string) (int, error) {
	task := s.store.GetTaskByID(taskID)
	if task == nil {
		return 0, fmt.Errorf("任务不存在: %s", taskID)
	}
	if !canEditTask(actor, isAdmin, task) {
		return 0, ErrCellForbidden
	}
	type job struct {
		key string
		gen int
	}
	var jobs []job
	s.cellMu.Lock()
	for k, e := range s.cells {
		if e.taskID != taskID || e.state != CellFailed || (field != "" && e.field != field) {
			continue
		}
		e.state, e.msg, e.at = CellQueued, "", time.Now()
		e.gen++
		jobs = append(jobs, job{k, e.gen})
	}
	s.cellMu.Unlock()
	for _, j := range jobs {
		go s.runCellWrite(j.key, j.gen)
	}
	return len(jobs), nil
}

func (s *WorkbenchService) runCellWrite(key string, gen int) {
	s.cellWriteMu.Lock() // 回写串行，避免打爆飞书频控
	defer s.cellWriteMu.Unlock()

	s.cellMu.Lock()
	e := s.cells[key]
	if e == nil || e.gen != gen {
		s.cellMu.Unlock()
		return
	}
	e.state = CellSyncing
	recordID, field, remote := e.recordID, e.field, e.remote
	s.cellMu.Unlock()

	var err error
	offline := false
	if s.cellWriteFn == nil {
		snap := s.cfg.Snapshot()
		offline = bitableOffline(&snap)
	}
	if !offline {
		for attempt := 0; ; attempt++ {
			err = s.writeCell(recordID, field, remote)
			if err == nil || attempt >= len(cellWriteBackoff) {
				break
			}
			time.Sleep(cellWriteBackoff[attempt])
		}
	}

	s.cellMu.Lock()
	defer s.cellMu.Unlock()
	if cur := s.cells[key]; cur == nil || cur.gen != gen {
		return // 期间又改过，由新的任务负责
	}
	e = s.cells[key]
	e.at = time.Now()
	switch {
	case err != nil:
		e.state, e.msg = CellFailed, err.Error()
		log.Printf("⚠️ 单元格回写多维表格失败（任务 %s 字段【%s】，本地值已保留，可在页面点同步图标重试）: %v", e.taskID, field, err)
	case offline:
		e.state, e.msg = CellOK, "离线/演示模式：只保存在工作台，未写入多维表格"
	default:
		e.state, e.msg = CellOK, "已回写多维表格"
	}
}

func (s *WorkbenchService) writeCell(recordID, field string, value interface{}) error {
	if s.cellWriteFn != nil {
		return s.cellWriteFn(recordID, field, value)
	}
	var err error
	s.WithActor(model.SeedAdminOpenID, func() {
		err = s.bitableService.UpdateRecordValue(recordID, field, value)
	})
	return err
}

// CellSyncStates 各开发项里单元格的回写状态（taskID → 列表）；只含在本次运行中改过的
func (s *WorkbenchService) CellSyncStates() map[string][]CellSyncItem {
	s.cellMu.Lock()
	defer s.cellMu.Unlock()
	out := map[string][]CellSyncItem{}
	for _, e := range s.cells {
		out[e.taskID] = append(out[e.taskID], CellSyncItem{Field: e.field, State: e.state, Msg: e.msg, At: e.at})
	}
	return out
}

// applyPendingCells 全量同步拉回的任务里，用「还没回写成功」的单元格值（排队、回写中、失败）覆盖多维表格的旧值
func (s *WorkbenchService) applyPendingCells(tasks []*model.Task) {
	s.cellMu.Lock()
	defer s.cellMu.Unlock()
	if len(s.cells) == 0 {
		return
	}
	byRecord := map[string]*model.Task{}
	for _, t := range tasks {
		if t != nil && t.BitableRecordID != "" {
			byRecord[t.BitableRecordID] = t
		}
	}
	for _, e := range s.cells {
		if e.state == CellOK {
			continue
		}
		t := byRecord[e.recordID]
		if t == nil {
			continue
		}
		if t.Fields == nil {
			t.Fields = map[string]interface{}{}
		}
		if e.local == nil {
			delete(t.Fields, e.field)
		} else {
			t.Fields[e.field] = e.local
		}
	}
}
