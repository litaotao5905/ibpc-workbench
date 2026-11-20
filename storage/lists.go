package storage

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// ErrListNotFound 清单不存在
var ErrListNotFound = errors.New("清单不存在")

func cloneListDef(d *model.ListDef) *model.ListDef {
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

func cloneListCache(c *model.ListCache) *model.ListCache {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Fields = cloneListFields(c.Fields)
	cp.Records = make([]model.ListRecord, len(c.Records))
	for i, r := range c.Records {
		cp.Records[i] = cloneListRecord(r)
	}
	return &cp
}

func cloneListFields(fields []model.ListField) []model.ListField {
	out := make([]model.ListField, len(fields))
	for i, field := range fields {
		if field.Multiple != nil {
			m := *field.Multiple
			field.Multiple = &m
		}
		field.Options = slices.Clone(field.Options)
		out[i] = field
	}
	return out
}

func cloneListRecord(record model.ListRecord) model.ListRecord {
	out := model.ListRecord{RecordID: record.RecordID, LastModifiedTime: record.LastModifiedTime, Fields: maps.Clone(record.Fields), Links: maps.Clone(record.Links)}
	if record.Images != nil {
		out.Images = make(map[string][]model.ListImage, len(record.Images))
		for name, images := range record.Images {
			out.Images[name] = slices.Clone(images)
		}
	}
	if record.LinkIDs != nil {
		out.LinkIDs = make(map[string][]string, len(record.LinkIDs))
		for name, ids := range record.LinkIDs {
			out.LinkIDs[name] = slices.Clone(ids)
		}
	}
	if record.UserIDs != nil {
		out.UserIDs = make(map[string][]string, len(record.UserIDs))
		for name, ids := range record.UserIDs {
			out.UserIDs[name] = slices.Clone(ids)
		}
	}
	return out
}

// ListListDefs 返回全部清单定义（按 order、创建时间排序）
func (s *Store) ListListDefs() []*model.ListDef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.ListDef, 0, len(s.data.ListDefs))
	for _, d := range s.data.ListDefs {
		out = append(out, cloneListDef(d))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// GetListDef 按 ID 取清单定义，不存在返回 nil
func (s *Store) GetListDef(id string) *model.ListDef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneListDef(s.data.ListDefs[id])
}

// CreateListDef 新建清单：生成 ID，order 为空时排到最后
func (s *Store) CreateListDef(d model.ListDef) (*model.ListDef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs == nil {
		s.data.ListDefs = map[string]*model.ListDef{}
	}
	now := time.Now()
	if d.Kind == model.ListKindDevelopment {
		d.ID = model.DevListID
		if s.data.ListDefs[d.ID] != nil {
			return cloneListDef(s.data.ListDefs[d.ID]), nil
		}
	} else {
		d.ID = fmt.Sprintf("lst_%d", now.UnixNano())
		for s.data.ListDefs[d.ID] != nil {
			now = now.Add(time.Nanosecond)
			d.ID = fmt.Sprintf("lst_%d", now.UnixNano())
		}
	}
	if d.Order <= 0 {
		max := 0
		for _, x := range s.data.ListDefs {
			if x.Order > max {
				max = x.Order
			}
		}
		d.Order = max + 10
	}
	d.CreatedAt, d.UpdatedAt = now, now
	cp := d
	s.data.ListDefs[d.ID] = &cp
	if err := s.save(); err != nil {
		delete(s.data.ListDefs, d.ID)
		return nil, err
	}
	return cloneListDef(&cp), nil
}

// UpdateListDef 修改清单定义（fn 在锁内修改；ID/CreatedAt 不可改）。数据表变化时清掉旧缓存。
func (s *Store) UpdateListDef(id string, fn func(d *model.ListDef)) (*model.ListDef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.data.ListDefs[id]
	if cur == nil {
		return nil, ErrListNotFound
	}
	next := *cur
	fn(&next)
	next.ID, next.CreatedAt, next.UpdatedAt = cur.ID, cur.CreatedAt, time.Now()
	tableChanged := next.AppToken != cur.AppToken || next.TableID != cur.TableID || next.ViewID != cur.ViewID
	prevCache := s.data.ListCaches[id]
	s.data.ListDefs[id] = &next
	if tableChanged {
		delete(s.data.ListCaches, id)
	}
	if err := s.save(); err != nil {
		s.data.ListDefs[id] = cur
		if prevCache != nil {
			s.data.ListCaches[id] = prevCache
		}
		return nil, err
	}
	return cloneListDef(&next), nil
}

// ReorderListDefs 按给定 ID 顺序重排 order（10,20,…）；未列出的排在后面保持原顺序
func (s *Store) ReorderListDefs(ids []string) error {
	cur := s.ListListDefs()
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.ListDefs
	s.data.ListDefs = maps.Clone(previous)
	seen := map[string]bool{}
	order := make([]string, 0, len(cur))
	for _, id := range ids {
		if s.data.ListDefs[id] != nil && !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	for _, d := range cur {
		if !seen[d.ID] && s.data.ListDefs[d.ID] != nil {
			order = append(order, d.ID)
		}
	}
	for i, id := range order {
		next := cloneListDef(s.data.ListDefs[id])
		next.Order = (i + 1) * 10
		s.data.ListDefs[id] = next
	}
	if err := s.save(); err != nil {
		s.data.ListDefs = previous
		return err
	}
	return nil
}

// DeleteListDef 删除清单定义及其本地缓存
func (s *Store) DeleteListDef(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	prior := s.data.ListDefs[id]
	cache := s.data.ListCaches[id]
	delete(s.data.ListDefs, id)
	delete(s.data.ListCaches, id)
	if err := s.save(); err != nil {
		s.data.ListDefs[id] = prior
		if cache != nil {
			s.data.ListCaches[id] = cache
		}
		return err
	}
	return nil
}

// GetListCache 取清单缓存副本；没有缓存返回空缓存（非 nil）
func (s *Store) GetListCache(id string) *model.ListCache {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c := s.data.ListCaches[id]; c != nil {
		return cloneListCache(c)
	}
	return &model.ListCache{Fields: []model.ListField{}, Records: []model.ListRecord{}}
}

// GetListFields returns the cached schema without copying every record.
func (s *Store) GetListFields(id string) []model.ListField {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if cached := s.data.ListCaches[id]; cached != nil {
		return cloneListFields(cached.Fields)
	}
	return nil
}

// SaveListData 同步成功：整体替换字段与记录，清除错误。清单已被删除时不写入。
func (s *Store) SaveListData(id string, fields []model.ListField, records []model.ListRecord, at time.Time) error {
	return s.SaveListSyncResult(id, 0, fields, records, at)
}

// SaveListSyncResult 同步成功：保存表 revision、字段与记录，清除错误。清单已被删除时不写入。
func (s *Store) SaveListSyncResult(id string, revision int64, fields []model.ListField, records []model.ListRecord, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	if s.data.ListCaches == nil {
		s.data.ListCaches = map[string]*model.ListCache{}
	}
	c := cloneListCache(&model.ListCache{Revision: revision, Fields: fields, Records: records})
	c.LastSyncedAt = at
	return s.saveListCacheLocked(id, c)
}

// TouchListSynced 远端表 revision 未变化时刷新 LastSyncedAt 与清空错误状态；仅状态有实质变化时落盘。
func (s *Store) TouchListSynced(id string, revision int64, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	c := s.data.ListCaches[id]
	if c == nil {
		return nil
	}
	needPersist := c.LastError != "" || !c.LastErrorAt.IsZero() || (revision > 0 && c.Revision != revision)
	if !needPersist {
		c.LastSyncedAt = at
		return nil
	}
	next := *c
	if revision > 0 {
		next.Revision = revision
	}
	next.LastSyncedAt = at
	next.LastError = ""
	next.LastErrorAt = time.Time{}
	return s.saveListCacheLocked(id, &next)
}

// SetListCachePartial records whether the saved snapshot covers the whole list.
func (s *Store) SetListCachePartial(id string, partial bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil || s.data.ListCaches[id] == nil {
		return ErrListNotFound
	}
	next := *s.data.ListCaches[id]
	next.Partial = partial
	return s.saveListCacheLocked(id, &next)
}

func (s *Store) saveListCacheLocked(id string, next *model.ListCache) error {
	if s.data.ListCaches == nil {
		s.data.ListCaches = make(map[string]*model.ListCache)
	}
	prior, existed := s.data.ListCaches[id]
	s.data.ListCaches[id] = next
	if err := s.save(); err != nil {
		if existed {
			s.data.ListCaches[id] = prior
		} else {
			delete(s.data.ListCaches, id)
		}
		return err
	}
	return nil
}

// UpsertListRecord merges a successful create response into the current cache.
func (s *Store) UpsertListRecord(id string, record model.ListRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	cache := &model.ListCache{}
	if prior := s.data.ListCaches[id]; prior != nil {
		*cache = *prior
		cache.Records = slices.Clone(prior.Records)
	}
	record = cloneListRecord(record)
	for i, current := range cache.Records {
		if current.RecordID == record.RecordID {
			cache.Records[i] = record
			return s.saveListCacheLocked(id, cache)
		}
	}
	cache.Records = append(cache.Records, record)
	return s.saveListCacheLocked(id, cache)
}

// SetListRecordField updates a single field in the current cache.
func (s *Store) SetListRecordField(id, recordID, field, value string) error {
	return s.UpdateCachedListRecord(id, recordID, map[string]string{field: value})
}

func (s *Store) UpdateCachedListRecord(id, recordID string, fields map[string]string) error {
	return s.UpdateCachedListRecordWithUsers(id, recordID, fields, nil)
}

func (s *Store) UpdateCachedListRecordWithUsers(id, recordID string, fields map[string]string, userIDs map[string][]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := s.data.ListCaches[id]
	if cache == nil {
		return nil
	}
	for i, old := range cache.Records {
		if old.RecordID != recordID {
			continue
		}
		next := *cache
		next.Records = slices.Clone(cache.Records)
		rec := cloneListRecord(old)
		if rec.Fields == nil {
			rec.Fields = make(map[string]string)
		}
		maps.Copy(rec.Fields, fields)
		for name, ids := range userIDs {
			if len(ids) == 0 {
				delete(rec.UserIDs, name)
				continue
			}
			if rec.UserIDs == nil {
				rec.UserIDs = make(map[string][]string)
			}
			rec.UserIDs[name] = slices.Clone(ids)
		}
		next.Records[i] = rec
		return s.saveListCacheLocked(id, &next)
	}
	return nil
}

// SaveListError 同步失败：保留旧数据，只记错误
func (s *Store) SaveListError(id, msg string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	next := model.ListCache{Fields: []model.ListField{}, Records: []model.ListRecord{}}
	if prior := s.data.ListCaches[id]; prior != nil {
		next = *prior
	}
	next.LastError = strings.TrimSpace(msg)
	next.LastErrorAt = at
	return s.saveListCacheLocked(id, &next)
}
