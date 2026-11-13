package storage

import (
	"sort"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// migrateTasksToDevListLocked 旧版开发清单任务（data.tasks）一次性转成通用清单缓存 ListCaches["dev"]，然后清空 tasks。
// record_id 与会话绑定迁移同一规则（model.DevRecordID：去掉 task_bt_ 前缀，模拟数据原样）。
// 通用清单已有缓存时不覆盖（只清空旧任务）。调用方须持有写锁。返回是否有改动。
func (s *Store) migrateTasksToDevListLocked() bool {
	if len(s.data.Tasks) == 0 {
		if s.data.Tasks != nil {
			s.data.Tasks = nil
		}
		return false
	}
	tasks := make([]*model.Task, 0, len(s.data.Tasks))
	for _, t := range s.data.Tasks {
		if t != nil {
			tasks = append(tasks, t)
		}
	}
	s.data.Tasks = nil
	if c := s.data.ListCaches[model.DevListID]; c != nil && len(c.Records) > 0 {
		return true
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		if a.SortOrder != b.SortOrder {
			if a.SortOrder == 0 || b.SortOrder == 0 {
				return b.SortOrder == 0
			}
			return a.SortOrder < b.SortOrder
		}
		if a.SeqNo != b.SeqNo {
			return a.SeqNo < b.SeqNo
		}
		return a.ID < b.ID
	})

	types := map[string]int{}
	var fields []model.ListField
	seen := map[string]bool{}
	for _, f := range s.data.BitableFields {
		name := strings.TrimSpace(f.FieldName)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		typ := f.Type
		if typ == 0 { // 旧缓存里只有 ui_type（如模拟数据）：按 ui_type 推出字段类型，日期/数字才能正确显示
			typ = map[string]int{"Text": 1, "Number": 2, "SingleSelect": 3, "MultiSelect": 4, "DateTime": 5, "User": 11}[f.UIType]
		}
		types[name] = typ
		fields = append(fields, model.ListField{Name: name, Type: typ, UIType: f.UIType, Primary: f.IsPrimary, Options: append([]string(nil), f.Options...)})
	}
	var extra []string
	for _, t := range tasks {
		for k := range t.Fields {
			if !seen[k] {
				seen[k] = true
				extra = append(extra, k)
			}
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		fields = append(fields, model.ListField{Name: k, Type: 1})
	}

	// 旧任务的父记录（ParentRecordID）放进关联字段的 link_ids，供父子树形显示；之后真实同步会覆盖
	parentField := ""
	for _, f := range fields {
		if f.Name == "父记录" {
			parentField = f.Name
			break
		}
	}
	if parentField == "" {
		for _, f := range fields {
			if f.Type == 18 || f.Type == 21 {
				parentField = f.Name
				break
			}
		}
	}

	if parentField == "" {
		for _, t := range tasks {
			if strings.TrimSpace(t.ParentRecordID) != "" { // 字段定义里没有关联字段（如模拟数据）：补一个「父记录」
				parentField = "父记录"
				fields = append(fields, model.ListField{Name: parentField, Type: 18, ReadOnly: true})
				break
			}
		}
	}

	records := make([]model.ListRecord, 0, len(tasks))
	for _, t := range tasks {
		rid := model.DevRecordID(t.ID)
		if rid == "" {
			continue
		}
		vals := make(map[string]string, len(t.Fields))
		for k, v := range t.Fields {
			if txt := strings.TrimSpace(feishu.FormatCellValue(v, types[k])); txt != "" {
				vals[k] = txt
			}
		}
		rec := model.ListRecord{RecordID: rid, Fields: vals}
		if p := strings.TrimSpace(t.ParentRecordID); p != "" && parentField != "" {
			rec.LinkIDs = map[string][]string{parentField: {p}}
		}
		records = append(records, rec)
	}
	if s.data.ListCaches == nil {
		s.data.ListCaches = map[string]*model.ListCache{}
	}
	s.data.ListCaches[model.DevListID] = &model.ListCache{Fields: fields, Records: records}
	return true
}

// migrateTaskWorkspaceScopesLocked 旧版「开发项」工作区关联范围 task:<开发项ID> 改为 item:dev:<record_id>。调用方须持有写锁。
func (s *Store) migrateTaskWorkspaceScopesLocked() bool {
	changed := false
	for _, scopes := range s.data.WorkspaceLinks {
		for scope, links := range scopes {
			old, ok := strings.CutPrefix(scope, "task:")
			if !ok {
				continue
			}
			delete(scopes, scope)
			changed = true
			if rid := model.DevRecordID(old); rid != "" {
				key := "item:" + model.DevListID + ":" + rid
				scopes[key] = append(scopes[key], links...)
			}
		}
	}
	return changed
}
