package storage

import (
	"sort"
	"strings"
	"time"

	"ibpc-workbench/model"
)

func cloneCommPins(in []model.UserCommPin) []model.UserCommPin {
	out := make([]model.UserCommPin, len(in))
	copy(out, in)
	return out
}

// GetCommPins 返回某人在某项目里保存的沟通群顺序（副本）。没有选过时返回 nil。
func (s *Store) GetCommPins(projectID, openID string) []model.UserCommPin {
	projectID, openID = strings.TrimSpace(projectID), strings.TrimSpace(openID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.CommPins == nil || projectID == "" || openID == "" {
		return nil
	}
	pins, saved := s.data.CommPins[projectID][openID]
	if !saved {
		return nil
	}
	return cloneCommPins(pins)
}

// SaveCommPins 整份替换某人在某项目里的沟通群清单。pins 为 nil 表示清空。
func (s *Store) SaveCommPins(projectID, openID string, pins []model.UserCommPin) error {
	projectID, openID = strings.TrimSpace(projectID), strings.TrimSpace(openID)
	if projectID == "" || openID == "" {
		return errNoOpenID
	}
	next := cloneCommPins(pins)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	users := s.data.CommPins[projectID]
	if users == nil {
		users = map[string][]model.UserCommPin{}
		s.data.CommPins[projectID] = users
	}
	prev, had := users[openID]
	for i := range next {
		for _, old := range prev {
			if old.ChatID == next[i].ChatID {
				next[i].ReadThrough, next[i].Unread = old.ReadThrough, old.Unread
				break
			}
		}
		if through := s.data.CommDefaultReads[projectID][openID][next[i].ChatID]; through.After(next[i].ReadThrough) {
			next[i].ReadThrough = through
		}
	}
	users[openID] = next
	if err := s.save(); err != nil {
		if had {
			users[openID] = prev
		} else {
			delete(users, openID)
		}
		return err
	}
	return nil
}

// CommPinProjects 返回有人把该群放进清单的项目 ID（升序）。协同群的事件不得调用这里。
func (s *Store) CommPinProjects(chatID string) []string {
	chatID = strings.TrimSpace(chatID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if chatID == "" || s.data.CommPins == nil {
		return nil
	}
	out := make([]string, 0)
	for pid, users := range s.data.CommPins {
		found := false
		for _, pins := range users {
			for _, pin := range pins {
				if pin.ChatID == chatID {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			out = append(out, pid)
		}
	}
	sort.Strings(out)
	return out
}

// ReconcileCommUnread counts the deduplicated window against each saved read position.
func (s *Store) ReconcileCommUnread(chatID string, messages map[string]model.CommChatMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := map[*model.UserCommPin]int{}
	for _, users := range s.data.CommPins {
		for _, pins := range users {
			for i := range pins {
				pin := &pins[i]
				if pin.ChatID != chatID {
					continue
				}
				unread := CountCommUnread(messages, pin.ReadThrough)
				if unread != pin.Unread {
					previous[pin] = pin.Unread
					pin.Unread = unread
				}
			}
		}
	}
	if len(previous) == 0 {
		return nil
	}
	if err := s.save(); err != nil {
		for pin, unread := range previous {
			pin.Unread = unread
		}
		return err
	}
	return nil
}

func CountCommUnread(messages map[string]model.CommChatMessage, through time.Time) int {
	unread := 0
	for _, msg := range messages {
		if msg.CreatedAt.After(through) {
			unread++
		}
	}
	return unread
}

func (s *Store) DefaultCommRead(projectID, openID, chatID string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.CommDefaultReads[projectID][openID][chatID]
}

// MarkCommRead updates a single pin, preserving concurrent list edits and newer read positions.
func (s *Store) MarkCommRead(projectID, openID, chatID string, through time.Time, messages map[string]model.CommChatMessage) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pins, saved := s.data.CommPins[projectID][openID]
	for i := range pins {
		pin := &pins[i]
		if pin.ChatID != chatID {
			continue
		}
		if !through.After(pin.ReadThrough) {
			return pin.Unread, nil
		}
		old := *pin
		pin.ReadThrough = through
		pin.Unread = CountCommUnread(messages, through)
		if err := s.save(); err != nil {
			*pin = old
			return 0, err
		}
		return pin.Unread, nil
	}
	if saved {
		return 0, nil
	}
	if s.data.CommDefaultReads == nil {
		s.data.CommDefaultReads = map[string]map[string]map[string]time.Time{}
	}
	users := s.data.CommDefaultReads[projectID]
	if users == nil {
		users = map[string]map[string]time.Time{}
		s.data.CommDefaultReads[projectID] = users
	}
	reads := users[openID]
	if reads == nil {
		reads = map[string]time.Time{}
		users[openID] = reads
	}
	old := reads[chatID]
	if !through.After(old) {
		return CountCommUnread(messages, old), nil
	}
	reads[chatID] = through
	if err := s.save(); err != nil {
		reads[chatID] = old
		return 0, err
	}
	return CountCommUnread(messages, through), nil
}
