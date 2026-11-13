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
	cp.Fields = make([]model.ListField, len(c.Fields))
	for i, f := range c.Fields {
		f.Options = slices.Clone(f.Options)
		cp.Fields[i] = f
	}
	cp.Records = make([]model.ListRecord, len(c.Records))
	for i, r := range c.Records {
		nr := model.ListRecord{RecordID: r.RecordID, Fields: maps.Clone(r.Fields)}
		if r.Links != nil {
			nr.Links = maps.Clone(r.Links)
		}
		if r.Images != nil {
			nr.Images = make(map[string][]model.ListImage, len(r.Images))
			for k, imgs := range r.Images {
				nr.Images[k] = slices.Clone(imgs)
			}
		}
		cp.Records[i] = nr
	}
	return &cp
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
	d.ID = fmt.Sprintf("lst_%d", now.UnixNano())
	for s.data.ListDefs[d.ID] != nil {
		now = now.Add(time.Nanosecond)
		d.ID = fmt.Sprintf("lst_%d", now.UnixNano())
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
	seen := map[string]bool{}
	order := make([]string, 0, len(cur))
	for _, id := range ids {
		if s.data.ListDefs[id] != nil && !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	for _, d := range cur {
		if !seen[d.ID] {
			order = append(order, d.ID)
		}
	}
	for i, id := range order {
		s.data.ListDefs[id].Order = (i + 1) * 10
	}
	return s.save()
}

// DeleteListDef 删除清单定义及其本地缓存
func (s *Store) DeleteListDef(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	delete(s.data.ListDefs, id)
	delete(s.data.ListCaches, id)
	return s.save()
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

// SaveListData 同步成功：整体替换字段与记录，清除错误。清单已被删除时不写入。
func (s *Store) SaveListData(id string, fields []model.ListField, records []model.ListRecord, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ListDefs[id] == nil {
		return ErrListNotFound
	}
	if s.data.ListCaches == nil {
		s.data.ListCaches = map[string]*model.ListCache{}
	}
	c := cloneListCache(&model.ListCache{Fields: fields, Records: records})
	c.LastSyncedAt = at
	s.data.ListCaches[id] = c
	return s.save()
}

// SetListRecordField 更新缓存中的一个字段，保留其他记录和同步状态。
func (s *Store) SetListRecordField(id, recordID, field, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := s.data.ListCaches[id]
	if cache == nil {
		return nil
	}
	for i := range cache.Records {
		rec := &cache.Records[i]
		if rec.RecordID != recordID {
			continue
		}
		if rec.Fields == nil {
			rec.Fields = make(map[string]string)
		}
		rec.Fields[field] = value
		return s.save()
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
	if s.data.ListCaches == nil {
		s.data.ListCaches = map[string]*model.ListCache{}
	}
	c := s.data.ListCaches[id]
	if c == nil {
		c = &model.ListCache{Fields: []model.ListField{}, Records: []model.ListRecord{}}
		s.data.ListCaches[id] = c
	}
	c.LastError = strings.TrimSpace(msg)
	c.LastErrorAt = at
	return s.save()
}
