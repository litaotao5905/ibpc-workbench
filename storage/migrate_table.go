package storage

import (
	"maps"
	"slices"
	"strings"

	"ibpc-workbench/model"
)

// MigrateStats 切换开发清单表后，会话绑定的迁移结果
type MigrateStats struct {
	Switched  bool // 判定为换了一张表（新旧记录 ID 完全不重叠）
	Rebound   int  // 按标题一致迁到新记录的绑定数
	Unmatched int  // 找不到对应开发项、转为通用的绑定数
}

// migrateTableSwitchLocked 开发清单换了一张表（新旧 record_id 完全不重叠）时，把会话绑定迁到新记录：
// 按开发项标题（去空白、不区分大小写）与新表唯一匹配的才迁移，其余转为通用会话（会话本身保留）。
// 同时把「开发项」维度的工作区关联（task:<旧ID>）改挂到新 ID。必须在新任务写入 s.data.Tasks 之前调用，调用方持有写锁。
func (s *Store) migrateTableSwitchLocked(newTasks map[string]*model.Task) MigrateStats {
	var st MigrateStats
	if len(s.data.Tasks) == 0 || len(newTasks) == 0 {
		return st
	}
	newRecords := make(map[string]bool, len(newTasks))
	for _, t := range newTasks {
		if t.BitableRecordID != "" {
			newRecords[t.BitableRecordID] = true
		}
	}
	for _, old := range s.data.Tasks {
		if old.BitableRecordID != "" && newRecords[old.BitableRecordID] {
			return st // 有重叠：只是同一张表的正常同步
		}
	}
	st.Switched = true

	norm := func(x string) string { return strings.ToLower(strings.Join(strings.Fields(x), "")) }
	byTitle := map[string][]*model.Task{}
	for _, t := range newTasks {
		if k := norm(t.Title); k != "" {
			byTitle[k] = append(byTitle[k], t)
		}
	}
	// 旧任务 ID → 新任务（标题唯一匹配）
	mapped := map[string]*model.Task{}
	for id, old := range s.data.Tasks {
		if c := byTitle[norm(old.Title)]; len(c) == 1 {
			mapped[id] = c[0]
		}
	}

	s.data.Conversations = maps.Clone(s.data.Conversations)
	for id, original := range s.data.Conversations {
		c := cloneConversation(original)
		s.data.Conversations[id] = c
		c.NormalizeBinding()
		if len(c.TaskIDs) == 0 && strings.TrimSpace(c.TaskCode) == "" {
			continue
		}
		var ids, codes []string
		seen := map[string]bool{}
		for _, id := range c.TaskIDs {
			nt := mapped[id]
			if nt == nil || seen[nt.ID] {
				st.Unmatched++
				continue
			}
			seen[nt.ID] = true
			ids = append(ids, nt.ID)
			codes = append(codes, nt.Code)
			st.Rebound++
		}
		if len(c.TaskIDs) == 0 { // 只有旧编号、没有开发项 ID 的老绑定：新表里没有对应编号，转通用
			st.Unmatched++
		}
		c.TaskIDs, c.TaskCodes = ids, codes
		c.TaskID, c.TaskCode = "", ""
		if len(ids) > 0 {
			c.TaskID, c.TaskCode = ids[0], codes[0]
		}
		c.BindingRev++
	}

	s.data.WorkspaceLinks = maps.Clone(s.data.WorkspaceLinks)
	for user, original := range s.data.WorkspaceLinks {
		scopes := maps.Clone(original)
		s.data.WorkspaceLinks[user] = scopes
		for scope, links := range original {
			if !strings.HasPrefix(scope, "task:") {
				continue
			}
			oldID := strings.TrimPrefix(scope, "task:")
			delete(scopes, scope)
			if nt := mapped[oldID]; nt != nil {
				scopes["task:"+nt.ID] = append(slices.Clone(scopes["task:"+nt.ID]), links...)
			}
		}
	}
	return st
}
