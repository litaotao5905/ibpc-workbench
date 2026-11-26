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

// GetCommPins 返回某人在某项目里保存的沟通群顺序（副本）。没有选过时是空切片。
func (s *Store) GetCommPins(projectID, openID string) []model.UserCommPin {
	projectID, openID = strings.TrimSpace(projectID), strings.TrimSpace(openID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.CommPins == nil || projectID == "" || openID == "" {
		return []model.UserCommPin{}
	}
	return cloneCommPins(s.data.CommPins[projectID][openID])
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
	if len(next) == 0 {
		delete(users, openID)
	} else {
		users[openID] = next
	}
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

// HasCommPin 报告该群是否在此人这个项目的清单里。
func (s *Store) HasCommPin(projectID, openID, chatID string) bool {
	for _, pin := range s.GetCommPins(projectID, openID) {
		if pin.ChatID == chatID {
			return true
		}
	}
	return false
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

// NoteCommUnread 给已读位置早于 at 的清单项加一条未读。同一条消息只能调用一次。
func (s *Store) NoteCommUnread(chatID string, at time.Time) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || at.IsZero() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.CommPins == nil {
		return
	}
	var touched []*model.UserCommPin
	for _, users := range s.data.CommPins {
		for _, pins := range users {
			for i := range pins {
				if pins[i].ChatID == chatID && at.After(pins[i].ReadThrough) {
					pins[i].Unread++
					touched = append(touched, &pins[i])
				}
			}
		}
	}
	if len(touched) == 0 {
		return
	}
	if err := s.save(); err != nil {
		for _, pin := range touched {
			if pin.Unread > 0 {
				pin.Unread--
			}
		}
	}
}
