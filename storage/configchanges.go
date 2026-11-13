package storage

import (
	"encoding/json"

	"ibpc-workbench/model"
)

// configChangeLimit 配置变更记录最多保留条数（超出丢最早的）
const configChangeLimit = 500

func cloneConfigChange(c model.ConfigChange) model.ConfigChange {
	if c.Diff != nil {
		c.Diff = append([]model.ConfigDiff(nil), c.Diff...)
	}
	if c.Before != nil {
		c.Before = append(json.RawMessage(nil), c.Before...)
	}
	return c
}

// AppendConfigChange 追加一条配置变更记录
func (s *Store) AppendConfigChange(c model.ConfigChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.data.ConfigChanges
	next := append(append([]model.ConfigChange(nil), prev...), cloneConfigChange(c))
	if len(next) > configChangeLimit {
		next = next[len(next)-configChangeLimit:]
	}
	s.data.ConfigChanges = next
	if err := s.save(); err != nil {
		s.data.ConfigChanges = prev
		return err
	}
	return nil
}

// ListConfigChanges 全部配置变更记录副本（新的在前）
func (s *Store) ListConfigChanges() []model.ConfigChange {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.ConfigChange, 0, len(s.data.ConfigChanges))
	for i := len(s.data.ConfigChanges) - 1; i >= 0; i-- {
		out = append(out, cloneConfigChange(s.data.ConfigChanges[i]))
	}
	return out
}

// GetConfigChange 按 ID 取一条记录
func (s *Store) GetConfigChange(id string) (model.ConfigChange, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.data.ConfigChanges {
		if c.ID == id {
			return cloneConfigChange(c), true
		}
	}
	return model.ConfigChange{}, false
}

// MarkConfigChangeReverted 标记某条记录已被撤销（revertID 为撤销所产生的新记录 ID）
func (s *Store) MarkConfigChangeReverted(id, revertID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.ConfigChanges {
		if s.data.ConfigChanges[i].ID == id {
			old := s.data.ConfigChanges[i].RevertedBy
			s.data.ConfigChanges[i].RevertedBy = revertID
			if err := s.save(); err != nil {
				s.data.ConfigChanges[i].RevertedBy = old
				return err
			}
			return nil
		}
	}
	return nil
}
