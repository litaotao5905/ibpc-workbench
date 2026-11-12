package storage

import (
	"time"

	"ibpc-workbench/model"
)

func cloneAIConfig(c *model.AIConfig) *model.AIConfig {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Temperature != nil {
		t := *c.Temperature
		cp.Temperature = &t
	}
	return &cp
}

// GetAIConfig 返回 AI 能力配置副本；未配置返回 nil
func (s *Store) GetAIConfig() *model.AIConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneAIConfig(s.data.AIConfig)
}

// SaveAIConfig 整体保存 AI 能力配置（更新时间由存储层写入）
func (s *Store) SaveAIConfig(c model.AIConfig) (*model.AIConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.data.AIConfig
	c.UpdatedAt = time.Now()
	s.data.AIConfig = cloneAIConfig(&c)
	if err := s.save(); err != nil {
		s.data.AIConfig = prev
		return nil, err
	}
	return cloneAIConfig(s.data.AIConfig), nil
}
