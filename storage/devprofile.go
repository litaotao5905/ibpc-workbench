package storage

import (
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// 开发者画像（开发机 / Git）与私密云文档记录都按 open_id 保存：每个人只能读写自己的那份。
// 旧版是一份全局数据，多人使用时会互相覆盖、甚至把一个人的凭据写进另一个人创建的文档里。

var errNoOpenID = errors.New("缺少 open_id")

func cloneDevProfile(p *model.DeveloperProfile) *model.DeveloperProfile {
	if p == nil {
		return nil
	}
	cp := *p
	cp.CustomEnv = maps.Clone(p.CustomEnv)
	if p.ConnectionNotes != nil {
		notes := *p.ConnectionNotes
		cp.ConnectionNotes = &notes
	}
	cp.Repos = slices.Clone(p.Repos)
	cp.Server.Credentials = slices.Clone(p.Server.Credentials)
	return &cp
}

func cloneDevDoc(d *model.DevDocRecord) *model.DevDocRecord {
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

// GetDevProfile 获取某个用户保存的开发者画像（深拷贝），没有则返回 nil
func (s *Store) GetDevProfile(openID string) *model.DeveloperProfile {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneDevProfile(s.data.DevProfiles[openID])
}

// SaveDevProfile 保存某个用户的开发者画像（保存副本；p 为 nil 表示删除）。落盘失败时回滚内存。
func (s *Store) SaveDevProfile(openID string, p *model.DeveloperProfile) error {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	prev, had := s.data.DevProfiles[openID]
	if p == nil {
		delete(s.data.DevProfiles, openID)
	} else {
		s.data.DevProfiles[openID] = cloneDevProfile(p)
	}
	if err := s.save(); err != nil {
		if had {
			s.data.DevProfiles[openID] = prev
		} else {
			delete(s.data.DevProfiles, openID)
		}
		return err
	}
	return nil
}

func (s *Store) GetProjectDevProfile(openID string) *model.DeveloperProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneDevProfile(s.data.ProjectDevProfiles[openID])
}

func (s *Store) SaveProjectDevProfile(openID string, p *model.DeveloperProfile) error {
	if strings.TrimSpace(openID) == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ProjectDevProfiles == nil {
		s.data.ProjectDevProfiles = make(map[string]*model.DeveloperProfile)
	}
	previous := s.data.ProjectDevProfiles[openID]
	s.data.ProjectDevProfiles[openID] = cloneDevProfile(p)
	if err := s.save(); err != nil {
		if previous == nil {
			delete(s.data.ProjectDevProfiles, openID)
		} else {
			s.data.ProjectDevProfiles[openID] = previous
		}
		return err
	}
	return nil
}

// CountDevProfiles 已保存画像的用户数（升级迁移时判断是否已经迁移过）
func (s *Store) CountDevProfiles() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.data.DevProfiles)
}

// GetDevDoc 获取某个用户的私密云文档记录（副本），没有则返回 nil
func (s *Store) GetDevDoc(openID string) *model.DevDocRecord {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneDevDoc(s.data.DevDocs[openID])
}

// SaveDevDoc 保存某个用户的私密云文档记录（保存副本；doc 为 nil 等同 ClearDevDoc）。落盘失败时回滚内存。
func (s *Store) SaveDevDoc(openID string, doc *model.DevDocRecord) error {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	prev, had := s.data.DevDocs[openID]
	if doc == nil {
		delete(s.data.DevDocs, openID)
	} else {
		s.data.DevDocs[openID] = cloneDevDoc(doc)
	}
	if err := s.save(); err != nil {
		if had {
			s.data.DevDocs[openID] = prev
		} else {
			delete(s.data.DevDocs, openID)
		}
		return err
	}
	return nil
}

// ClearDevDoc 清除某个用户的私密云文档记录（下次附带凭据发起时重建）
func (s *Store) ClearDevDoc(openID string) error {
	return s.SaveDevDoc(openID, nil)
}

// discardLegacyDevDocLocked 作废旧版的全局私密文档记录。调用方须持有写锁，返回是否修改了内存数据。
// 旧版文档是用全局画像生成的，可能混有多个人的开发机 / Git 凭据，不能再按人沿用；
// 飞书上的旧文档无法在这里自动删除，只在日志里提示。
func (s *Store) discardLegacyDevDocLocked() bool {
	if s.data.DevDoc == nil {
		return false
	}
	log.Printf("⚠️ 旧版全局私密云文档记录已作废（文档里可能混有多人的开发机 / Git 凭据，请到飞书云空间手动删除）: %s", s.data.DevDoc.URL)
	s.data.DevDoc = nil
	return true
}

// MarkDevDocRevoked 记下某个用户作废私密文档的时间（此前会话里带的文档链接不再作为「最近一次附带」展示）
func (s *Store) MarkDevDocRevoked(openID string) error {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.DevDocRevokedAt
	s.data.DevDocRevokedAt = maps.Clone(previous)
	if s.data.DevDocRevokedAt == nil {
		s.data.DevDocRevokedAt = make(map[string]time.Time)
	}
	s.data.DevDocRevokedAt[openID] = time.Now()
	if err := s.save(); err != nil {
		s.data.DevDocRevokedAt = previous
		return err
	}
	return nil
}

// LatestDevDocFromConversations 某个用户最近一次附带连接信息发起会话时用的私密文档（早期版本没有复用记录时的兜底）。
// 只取该用户本人发起的、且在最近一次作废之后创建的会话；没有则 ok=false。
func (s *Store) LatestDevDocFromConversations(openID string) (url string, createdAt time.Time, ok bool) {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return "", time.Time{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	revoked := s.data.DevDocRevokedAt[openID]
	for _, c := range s.data.Conversations {
		if c.CreatorID != openID || strings.TrimSpace(c.DocURL) == "" || !c.CreatedAt.After(revoked) {
			continue
		}
		if !ok || c.CreatedAt.After(createdAt) {
			url, createdAt, ok = c.DocURL, c.CreatedAt, true
		}
	}
	return url, createdAt, ok
}
