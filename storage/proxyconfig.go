package storage

import (
	"time"

	"ibpc-workbench/model"
)

func (s *Store) GetProxyConfig() *model.ProxyConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.ProxyConfig == nil {
		return nil
	}
	cfg := *s.data.ProxyConfig
	return &cfg
}

func (s *Store) SaveProxyConfig(cfg model.ProxyConfig) (*model.ProxyConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.data.ProxyConfig
	cfg.UpdatedAt = time.Now()
	saved := cfg
	s.data.ProxyConfig = &saved
	if err := s.save(); err != nil {
		s.data.ProxyConfig = prev
		return nil, err
	}
	return &cfg, nil
}
