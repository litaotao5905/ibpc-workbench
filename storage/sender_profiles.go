package storage

import (
	"maps"
	"time"
)

type SenderProfile struct {
	Name    string    `json:"name,omitempty"`
	Avatar  string    `json:"avatar,omitempty"`
	RetryAt time.Time `json:"retry_at"`
}

func (s *Store) SenderProfile(id string) SenderProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.SenderProfiles[id]
}

func (s *Store) SenderProfiles() map[string]SenderProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.data.SenderProfiles)
}

func (s *Store) SaveSenderProfiles(updates map[string]SenderProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.SenderProfiles == nil {
		s.data.SenderProfiles = make(map[string]SenderProfile)
	}
	maps.Copy(s.data.SenderProfiles, updates)
	// Retain new resolutions in memory even if persistence is temporarily unavailable.
	return s.save()
}

// BackfillMessageSenders updates only sender metadata under the store lock.
func (s *Store) BackfillMessageSenders(convID string, profiles map[string]SenderProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, msg := range s.data.Messages[convID] {
		if msg == nil || msg.SenderType != "user" || (msg.SenderAvatar != "" && msg.SenderName != "项目协作者" && msg.SenderName != "") {
			continue
		}
		profile := profiles[msg.SenderID]
		if profile.Name != "" && (msg.SenderName == "" || msg.SenderName == "项目协作者") {
			msg.SenderName = profile.Name
			changed = true
		}
		if profile.Avatar != "" && msg.SenderAvatar == "" {
			msg.SenderAvatar = profile.Avatar
			changed = true
		}
	}
	if changed {
		return s.save()
	}
	return nil
}
