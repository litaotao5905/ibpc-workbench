package service

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

// 会话 ↔ 开发项多对多绑定，并与多维表格「开发任务」表双向同步（冲突时以工作台为准）。
//
// 每个会话本地记：对应行 record_id（TaskRowID）、上次两边一致时的关联快照（TaskRowLinks，TaskRowSynced=快照有效）、
// 工作台侧有未推送修改（TaskRowDirty）。规则见 planTaskRows。

// taskRowConv 计划用的会话绑定状态
type taskRowConv struct {
	ConvID   string
	Title    string
	Creator  string
	Links    []string // 当前绑定的开发项 record_id（本地找不到 record_id 的开发项不计）
	RowID    string
	Snapshot []string
	Synced   bool
	Dirty    bool
	Rev      int
}

// taskRowAction 一个会话的同步动作
type taskRowAction struct {
	ConvID string
	Rev    int
	// 写表格：Create=新建行；Update=更新 RowID 行
	Create bool
	Update bool
	Write  feishu.TaskTableWrite
	// RowID 成功后记录的行 record_id（新建时由写入结果填）
	RowID string
	// Adopt 采纳表格里的关联写回本地会话（AdoptLinks 为开发清单 record_id）
	Adopt      bool
	AdoptLinks []string
	// Snapshot 成功后记录为两边一致的关联快照
	Snapshot []string
	// ClearRow 行已不存在且本地没有绑定：清除本地的行信息与未推送标记
	ClearRow bool
}

// sameLinkSet 两组关联是否为同一集合（不计顺序与重复）
func sameLinkSet(a, b []string) bool {
	return slices.Equal(sortedUnique(a), sortedUnique(b))
}

func sortedUnique(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// knownLinks 只保留本地开发清单里存在的 record_id（去重，保持顺序）
func knownLinks(links []string, known map[string]bool) []string {
	out := make([]string, 0, len(links))
	seen := map[string]bool{}
	for _, l := range links {
		if known[l] && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// planTaskRows 双向合并判定（纯函数）。
//   - 只给绑定了至少 1 个开发项的会话建行；全部解绑后保留该行、清空关联。
//   - 本地有未推送修改（或从未与表格对上过、且本地已有绑定）→ 工作台覆盖表格；
//   - 否则表格里的关联 ≠ 快照 → 采纳表格的值写回本地；
//   - 否则以本地为准（必要时更新标题 / 发起人 / 关联）。
//   - 表格里会话ID 找不到本地会话的行忽略；关联里本地不存在的开发项忽略；同一会话多行只看已记录的那行（否则第一行）。
func planTaskRows(convs []taskRowConv, rows []feishu.TaskTableRow, known map[string]bool) []taskRowAction {
	byConv := map[string][]feishu.TaskTableRow{}
	for _, r := range rows {
		if r.ConvID != "" && r.RecordID != "" {
			byConv[r.ConvID] = append(byConv[r.ConvID], r)
		}
	}
	var actions []taskRowAction
	for _, c := range convs {
		var row *feishu.TaskTableRow
		cands := byConv[c.ConvID]
		for i := range cands {
			if c.RowID != "" && cands[i].RecordID == c.RowID {
				row = &cands[i]
				break
			}
		}
		if row == nil && len(cands) > 0 {
			row = &cands[0]
		}
		local := knownLinks(c.Links, known)

		if row == nil {
			if len(local) > 0 {
				actions = append(actions, taskRowAction{
					ConvID: c.ConvID, Rev: c.Rev, Create: true,
					Write:    feishu.TaskTableWrite{ConvID: c.ConvID, Title: c.Title, Creator: c.Creator, Links: local},
					Snapshot: local,
				})
			} else if c.RowID != "" || c.Dirty || c.Synced {
				actions = append(actions, taskRowAction{ConvID: c.ConvID, Rev: c.Rev, ClearRow: true})
			}
			continue
		}

		table := knownLinks(row.Links, known)
		final := local
		adopt := false
		localWins := c.Dirty || (!c.Synced && len(local) > 0)
		if !localWins {
			snapshot := c.Snapshot
			if !c.Synced {
				snapshot = nil
			}
			if !sameLinkSet(table, snapshot) {
				final = table
				adopt = !slices.Equal(table, local)
			}
		}
		a := taskRowAction{ConvID: c.ConvID, Rev: c.Rev, RowID: row.RecordID, Snapshot: final, Adopt: adopt}
		if adopt {
			a.AdoptLinks = final
		}
		creatorDiff := c.Creator != "" && row.Creator != c.Creator
		if !sameLinkSet(table, final) || row.Title != c.Title || creatorDiff {
			a.Update = true
			a.Write = feishu.TaskTableWrite{RecordID: row.RecordID, ConvID: c.ConvID, Title: c.Title, Creator: c.Creator, Links: final}
		}
		if a.Update || a.Adopt || c.Dirty || !c.Synced || c.RowID != row.RecordID || !slices.Equal(sortedUnique(c.Snapshot), sortedUnique(final)) {
			actions = append(actions, a)
		}
	}
	return actions
}

// taskRowConvState 会话 → 计划状态（关联用开发项的 record_id）
func taskRowConvState(c *model.Conversation, recordOf map[string]string) taskRowConv {
	links := make([]string, 0, len(c.TaskIDs))
	for _, id := range c.TaskIDs {
		if rid := recordOf[id]; rid != "" {
			links = append(links, rid)
		}
	}
	return taskRowConv{
		ConvID:   c.ID,
		Title:    strings.TrimSpace(c.Title),
		Creator:  strings.TrimSpace(c.CreatorName),
		Links:    links,
		RowID:    c.TaskRowID,
		Snapshot: c.TaskRowLinks,
		Synced:   c.TaskRowSynced,
		Dirty:    c.TaskRowDirty,
		Rev:      c.BindingRev,
	}
}

// taskTableEnabled 「开发任务」表同步是否可用（mock / 离线 / 未配置多维表格 / 配置关闭时不访问飞书）
func (s *WorkbenchService) taskTableEnabled() bool {
	snap := s.cfg.Snapshot()
	return snap.Bitable.Enabled && !bitableOffline(&snap) && bitableConfigured(&snap) && !snap.Bitable.TaskTable.Disabled
}

// syncTaskTable 与「开发任务」表双向同步。onlyConvIDs 为空=全部会话（全量同步开发清单时），否则只处理这些会话（工作台改绑定后立即推送）。
// 失败只记日志：未推送标记保留，下次同步重试。调用方须持有 actorMu（写入身份与回写排序相同）。
func (s *WorkbenchService) syncTaskTable(onlyConvIDs ...string) {
	if !s.taskTableEnabled() {
		return
	}
	s.taskRowMu.Lock()
	defer s.taskRowMu.Unlock()

	snap := s.cfg.Snapshot()
	tc := snap.Bitable.TaskTable.WithDefaults()
	tableID, err := s.bitableService.ResolveTaskTable(tc)
	if err != nil {
		msg := err.Error()
		if s.taskTableLastErr != msg {
			s.taskTableLastErr = msg
			if errors.Is(err, feishu.ErrTaskTableNotFound) {
				log.Printf("ℹ️ 「开发任务」表同步未启用: %v", err)
			} else {
				log.Printf("⚠️ 「开发任务」表同步失败（下次同步重试）: %v", err)
			}
		}
		return
	}
	rows, err := s.bitableService.ListTaskTableRows(tableID, tc)
	if err != nil {
		log.Printf("⚠️ 读取「开发任务」表失败（下次同步重试）: %v", err)
		return
	}
	s.taskTableLastErr = ""

	tasks := s.store.GetAllTasks()
	known := make(map[string]bool, len(tasks))
	recordOf := make(map[string]string, len(tasks))
	taskOfRecord := make(map[string]*model.Task, len(tasks))
	for _, t := range tasks {
		if t.BitableRecordID != "" {
			known[t.BitableRecordID] = true
			recordOf[t.ID] = t.BitableRecordID
			taskOfRecord[t.BitableRecordID] = t
		}
	}
	only := map[string]bool{}
	for _, id := range onlyConvIDs {
		only[id] = true
	}
	var states []taskRowConv
	for _, c := range s.store.GetRawConversations() {
		if len(only) > 0 && !only[c.ID] {
			continue
		}
		states = append(states, taskRowConvState(c, recordOf))
	}
	actions := planTaskRows(states, rows, known)
	if len(actions) == 0 {
		return
	}

	// 批量写表格：新建一批、更新一批（每批最多 500 条），不逐行请求
	ok := make([]bool, len(actions))
	var creates, updates []feishu.TaskTableWrite
	var createIdx, updateIdx []int
	for i, a := range actions {
		switch {
		case a.Create:
			creates = append(creates, a.Write)
			createIdx = append(createIdx, i)
		case a.Update:
			updates = append(updates, a.Write)
			updateIdx = append(updateIdx, i)
		default:
			ok[i] = true
		}
	}
	if len(creates) > 0 {
		ids, err := s.bitableService.CreateTaskTableRows(tableID, tc, creates)
		if err != nil {
			log.Printf("⚠️ 「开发任务」表新增行失败（下次同步重试）: %v", err)
		}
		for j, i := range createIdx {
			if j < len(ids) && ids[j] != "" {
				actions[i].RowID = ids[j]
				ok[i] = true
			}
		}
	}
	if len(updates) > 0 {
		res, err := s.bitableService.UpdateTaskTableRows(tableID, tc, updates)
		if err != nil {
			log.Printf("⚠️ 「开发任务」表更新行失败（下次同步重试）: %v", err)
		}
		for j, i := range updateIdx {
			ok[i] = j < len(res) && res[j]
		}
	}

	created, updated, adopted := 0, 0, 0
	if err := s.store.BatchConversations(func(b *storage.ConversationBatch) {
		for i, a := range actions {
			if !ok[i] {
				continue
			}
			c := b.Get(a.ConvID)
			if c == nil {
				continue
			}
			if a.Create {
				created++
			} else if a.Update {
				updated++
			}
			if a.ClearRow {
				c.TaskRowID, c.TaskRowLinks, c.TaskRowSynced = "", nil, false
				if c.BindingRev == a.Rev {
					c.TaskRowDirty = false
				}
				b.MarkChanged()
				continue
			}
			c.TaskRowID = a.RowID
			if c.BindingRev != a.Rev {
				// 推送期间绑定又改过：只记行号，保留未推送标记，下次再推
				b.MarkChanged()
				continue
			}
			if a.Adopt {
				ids := make([]string, 0, len(a.AdoptLinks))
				codes := make([]string, 0, len(a.AdoptLinks))
				for _, rid := range a.AdoptLinks {
					if t := taskOfRecord[rid]; t != nil {
						ids = append(ids, t.ID)
						codes = append(codes, t.Code)
					}
				}
				c.SetBinding(ids, codes)
				c.BindingManual = true
				adopted++
			}
			c.TaskRowLinks = slices.Clone(a.Snapshot)
			c.TaskRowSynced = true
			c.TaskRowDirty = false
			b.MarkChanged()
		}
	}); err != nil {
		log.Printf("⚠️ 保存「开发任务」表同步结果失败: %v", err)
		return
	}
	if created+updated+adopted > 0 {
		log.Printf("🔗 「开发任务」表同步：新建 %d 行、更新 %d 行、采纳表格修改 %d 个会话", created, updated, adopted)
	}
}

// BindConversationTasks 用一组开发项替换会话的绑定（多对多）。taskIDs 为空=清空全部绑定。
// 每项可以是任务 ID，也可以是开发编号；全部校验存在，按传入顺序去重，第一个为主开发项。
// 记为手动绑定（飞书话题同步不再自动改）；绑定有变化时立即尝试推送到「开发任务」表，失败下次同步重试。
func (s *WorkbenchService) BindConversationTasks(convID string, taskIDs []string) (*model.Conversation, error) {
	convID = strings.TrimSpace(convID)
	if s.store.GetConversationByID(convID) == nil {
		return nil, fmt.Errorf("%w: %s", storage.ErrConversationNotFound, convID)
	}
	var ids, codes []string
	seen := map[string]bool{}
	for _, raw := range taskIDs {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "general") || strings.EqualFold(raw, "none") {
			continue
		}
		task := s.store.GetTaskByID(raw)
		if task == nil {
			task = s.store.GetTaskByCode(raw)
		}
		if task == nil {
			return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, raw)
		}
		if seen[task.ID] {
			continue
		}
		seen[task.ID] = true
		ids = append(ids, task.ID)
		codes = append(codes, task.Code)
	}

	changed := false
	if err := s.store.UpdateConversationFn(convID, func(c *model.Conversation) {
		c.BindingManual = true
		if c.SetBinding(ids, codes) {
			changed = true
			c.BindingRev++
			c.TaskRowDirty = true
		}
	}); err != nil {
		return nil, err
	}
	if changed {
		s.syncTaskTable(convID)
	}
	return s.store.GetConversationByID(convID), nil
}
