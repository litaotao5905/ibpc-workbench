package storage

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// sessionTTL 登录会话有效期。过期后必须重新走飞书登录。
const sessionTTL = 7 * 24 * time.Hour

func cloneWorkbenchUser(u *model.WorkbenchUser) *model.WorkbenchUser {
	if u == nil {
		return nil
	}
	cp := *u
	return &cp
}

func (s *Store) ensureMapsLocked() {
	if s.data.UserAuths == nil {
		s.data.UserAuths = map[string]*model.FeishuUserAuth{}
	}
	if s.data.Users == nil {
		s.data.Users = map[string]*model.WorkbenchUser{}
	}
	if s.data.RemovedUsers == nil {
		s.data.RemovedUsers = map[string]time.Time{}
	}
	if s.data.Sessions == nil {
		s.data.Sessions = map[string]*model.Session{}
	}
	if s.data.DevProfiles == nil {
		s.data.DevProfiles = map[string]*model.DeveloperProfile{}
	}
	if s.data.DevDocs == nil {
		s.data.DevDocs = map[string]*model.DevDocRecord{}
	}
	if s.data.CommPins == nil {
		s.data.CommPins = map[string]map[string][]model.UserCommPin{}
	}
}

// ensureSeedLocked 保证种子管理员存在且角色为 admin，并把已停用的旧 ID 从管理员降为成员。
// 调用方须持有写锁。返回是否修改了内存数据。
func (s *Store) ensureSeedLocked() bool {
	s.ensureMapsLocked()
	changed := false
	now := time.Now()
	u, ok := s.data.Users[model.SeedAdminOpenID]
	if !ok || u == nil {
		s.data.Users[model.SeedAdminOpenID] = &model.WorkbenchUser{
			OpenID:    model.SeedAdminOpenID,
			Name:      model.SeedAdminName,
			Role:      model.RoleAdmin,
			CreatedAt: now,
			UpdatedAt: now,
		}
		changed = true
	} else {
		if u.OpenID == "" {
			u.OpenID = model.SeedAdminOpenID
			changed = true
		}
		if u.Name == "" {
			u.Name = model.SeedAdminName
			changed = true
		}
		if u.Role != model.RoleAdmin {
			u.Role = model.RoleAdmin
			u.UpdatedAt = now
			changed = true
		}
	}
	if old, ok := s.data.Users[model.ObsoleteAdminOpenID]; ok && old != nil && old.Role == model.RoleAdmin {
		old.Role = model.RoleMember
		old.UpdatedAt = now
		changed = true
	}
	return changed
}

// migrateUserAuthLocked 把旧版单槽 user_auth 复制进按 open_id 索引的表（不覆盖已有条目）。
func (s *Store) migrateUserAuthLocked() bool {
	s.ensureMapsLocked()
	if s.data.UserAuth == nil || s.data.UserAuth.OpenID == "" {
		return false
	}
	if _, ok := s.data.UserAuths[s.data.UserAuth.OpenID]; ok {
		return false
	}
	s.data.UserAuths[s.data.UserAuth.OpenID] = cloneUserAuth(s.data.UserAuth)
	return true
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Store) countAdminsLocked() int {
	n := 0
	for _, u := range s.data.Users {
		if u != nil && u.Role == model.RoleAdmin {
			n++
		}
	}
	return n
}

func (s *Store) purgeExpiredSessionsLocked(now time.Time) bool {
	purged := false
	for id, sess := range s.data.Sessions {
		if sess == nil || !now.Before(sess.ExpiresAt) {
			delete(s.data.Sessions, id)
			purged = true
		}
	}
	return purged
}

// GetUserAuthByOpenID 读取某个登录用户自己的飞书个人令牌（副本）。
func (s *Store) GetUserAuthByOpenID(openID string) *model.FeishuUserAuth {
	s.mu.RLock()
	defer s.mu.RUnlock()
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil
	}
	if a, ok := s.data.UserAuths[openID]; ok {
		return cloneUserAuth(a)
	}
	if s.data.UserAuth != nil && s.data.UserAuth.OpenID == openID {
		return cloneUserAuth(s.data.UserAuth)
	}
	return nil
}

// ListUserAuths 返回全部个人令牌副本（按 open_id 去重，并包含尚未写入索引的旧单槽）。
func (s *Store) ListUserAuths() []*model.FeishuUserAuth {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.FeishuUserAuth, 0, len(s.data.UserAuths)+1)
	seen := map[string]bool{}
	for id, a := range s.data.UserAuths {
		if a == nil {
			continue
		}
		seen[id] = true
		out = append(out, cloneUserAuth(a))
	}
	if s.data.UserAuth != nil && (s.data.UserAuth.OpenID == "" || !seen[s.data.UserAuth.OpenID]) {
		out = append(out, cloneUserAuth(s.data.UserAuth))
	}
	return out
}

// DeleteUserAuth 删除指定 open_id 的个人令牌。旧单槽若属于同一人一并清除。
func (s *Store) DeleteUserAuth(openID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	openID = strings.TrimSpace(openID)
	previousSlot, previous := s.data.UserAuth, s.data.UserAuths[openID]
	if openID != "" {
		delete(s.data.UserAuths, openID)
	}
	// 旧版单槽：属于该用户、或没有 open_id（单用户时代遗留，归种子管理员）时一并清掉；别人的不动
	if s.data.UserAuth != nil && (openID == "" || s.data.UserAuth.OpenID == openID ||
		(s.data.UserAuth.OpenID == "" && openID == model.SeedAdminOpenID)) {
		s.data.UserAuth = nil
	}
	if err := s.save(); err != nil {
		s.data.UserAuth = previousSlot
		if previous != nil {
			s.data.UserAuths[openID] = previous
		}
		return err
	}
	return nil
}

// ListWorkbenchUsers 返回成员副本，管理员在前。
func (s *Store) ListWorkbenchUsers() []*model.WorkbenchUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.WorkbenchUser, 0, len(s.data.Users))
	for _, u := range s.data.Users {
		if u == nil {
			continue
		}
		out = append(out, cloneWorkbenchUser(u))
	}
	sortWorkbenchUsers(out)
	return out
}

func sortWorkbenchUsers(out []*model.WorkbenchUser) {
	// 本地排序，避免在热路径引入额外分配以外的依赖。
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && workbenchUserLess(out[j], out[j-1]) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
}

func workbenchUserLess(a, b *model.WorkbenchUser) bool {
	if a.Role != b.Role {
		return a.Role == model.RoleAdmin
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.OpenID < b.OpenID
}

// UserByOpenID 返回成员副本；不存在时 nil。
func (s *Store) UserByOpenID(openID string) *model.WorkbenchUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneWorkbenchUser(s.data.Users[strings.TrimSpace(openID)])
}

// UpsertWorkbenchUser 新增或更新成员。角色只能是 admin / member。
func (s *Store) UpsertWorkbenchUser(openID, name, role string) (*model.WorkbenchUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	_ = s.ensureSeedLocked()
	openID = strings.TrimSpace(openID)
	name = strings.TrimSpace(name)
	role = strings.TrimSpace(role)
	if role == "" {
		role = model.RoleMember
	}
	if !model.ValidRole(role) {
		return nil, fmt.Errorf("角色只能是 admin 或 member")
	}
	if openID == model.ObsoleteAdminOpenID && role == model.RoleAdmin {
		return nil, model.ErrObsoleteAdmin
	}
	if openID == model.SeedAdminOpenID && role != model.RoleAdmin {
		return nil, model.ErrSeedProtected
	}
	now := time.Now()
	previous := s.data.Users[openID]
	u := cloneWorkbenchUser(previous)
	if u == nil {
		u = &model.WorkbenchUser{OpenID: openID, CreatedAt: now}
	}
	if u.Role == model.RoleAdmin && role != model.RoleAdmin && s.countAdminsLocked() <= 1 {
		return nil, model.ErrLastAdmin
	}
	u.Role = role
	if name != "" {
		u.Name = name
	}
	if u.OpenID == "" {
		u.OpenID = openID
	}
	u.UpdatedAt = now
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	s.data.Users[openID] = u
	prevRemovedAt, hadRemoved := s.data.RemovedUsers[openID]
	delete(s.data.RemovedUsers, openID)
	if err := s.save(); err != nil {
		if previous != nil {
			s.data.Users[openID] = previous
		} else {
			delete(s.data.Users, openID)
		}
		if hadRemoved {
			s.data.RemovedUsers[openID] = prevRemovedAt
		}
		return nil, err
	}
	return cloneWorkbenchUser(u), nil
}

// RemoveWorkbenchUser 移除成员并吊销其会话与个人令牌。种子管理员不可移除。
func (s *Store) RemoveWorkbenchUser(openID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	openID = strings.TrimSpace(openID)
	if openID == model.SeedAdminOpenID {
		return model.ErrSeedProtected
	}
	u := s.data.Users[openID]
	if u == nil {
		return fmt.Errorf("用户不存在")
	}
	if u.Role == model.RoleAdmin && s.countAdminsLocked() <= 1 {
		return model.ErrLastAdmin
	}
	previous := s.data
	s.data.Users = maps.Clone(previous.Users)
	s.data.RemovedUsers = maps.Clone(previous.RemovedUsers)
	if s.data.RemovedUsers == nil {
		s.data.RemovedUsers = map[string]time.Time{}
	}
	s.data.RemovedUsers[openID] = time.Now()
	s.data.Sessions = maps.Clone(previous.Sessions)
	s.data.UserAuths = maps.Clone(previous.UserAuths)
	s.data.DevProfiles = maps.Clone(previous.DevProfiles)
	s.data.DevDocs = maps.Clone(previous.DevDocs)
	s.data.ProjectDevProfiles = maps.Clone(previous.ProjectDevProfiles)
	s.data.PersonalPrompts = maps.Clone(previous.PersonalPrompts)
	s.data.PersonalSkills = maps.Clone(previous.PersonalSkills)
	delete(s.data.Users, openID)
	for id, sess := range s.data.Sessions {
		if sess != nil && sess.OpenID == openID {
			delete(s.data.Sessions, id)
		}
	}
	delete(s.data.UserAuths, openID)
	delete(s.data.DevProfiles, openID)
	delete(s.data.DevDocs, openID)
	delete(s.data.ProjectDevProfiles, openID)
	delete(s.data.PersonalPrompts, openID)
	delete(s.data.PersonalSkills, openID)
	if s.data.UserAuth != nil && s.data.UserAuth.OpenID == openID {
		s.data.UserAuth = nil
	}
	if err := s.save(); err != nil {
		s.data = previous
		return err
	}
	return nil
}

// AdmitOAuthUser 飞书登录成功后的准入：
// 1. 若已被管理员显式移除且未重新添加，则拒绝登录；
// 2. 首次登录的飞书同企业账号会自动加入全局成员表（role=member），但不加入任何项目（0 项目状态）；
// 3. 已开通账号同步姓名、头像等画像并更新最近登录时间。
func (s *Store) AdmitOAuthUser(auth *model.FeishuUserAuth) (*model.WorkbenchUser, error) {
	if auth == nil || strings.TrimSpace(auth.OpenID) == "" {
		return nil, fmt.Errorf("缺少 open_id")
	}
	openID := strings.TrimSpace(auth.OpenID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	changed := s.ensureSeedLocked()
	if _, removed := s.data.RemovedUsers[openID]; removed {
		if changed {
			_ = s.save()
		}
		return nil, model.ErrNotMember
	}
	now := time.Now()
	previous := s.data.Users[openID]
	u := cloneWorkbenchUser(previous)
	if u == nil {
		u = &model.WorkbenchUser{
			OpenID:    openID,
			Role:      model.RoleMember,
			CreatedAt: now,
		}
	} else if !model.ValidRole(u.Role) {
		if changed {
			_ = s.save()
		}
		return nil, model.ErrNotMember
	}
	if auth.Name != "" {
		u.Name = auth.Name
	}
	if auth.EnName != "" {
		u.EnName = auth.EnName
	}
	if auth.AvatarURL != "" {
		u.AvatarURL = auth.AvatarURL
	}
	if auth.Email != "" {
		u.Email = auth.Email
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.LastLoginAt = now
	u.UpdatedAt = now
	s.data.Users[openID] = u
	if err := s.save(); err != nil {
		if previous != nil {
			s.data.Users[openID] = previous
		} else {
			delete(s.data.Users, openID)
		}
		return nil, err
	}
	return cloneWorkbenchUser(u), nil
}

// CreateSession 为已开通的 open_id 签发会话。
func (s *Store) CreateSession(openID string) (*model.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	openID = strings.TrimSpace(openID)
	u := s.data.Users[openID]
	if u == nil || !model.ValidRole(u.Role) {
		return nil, model.ErrNotMember
	}
	now := time.Now()
	_ = s.purgeExpiredSessionsLocked(now)
	id, err := randomToken(32)
	if err != nil {
		return nil, fmt.Errorf("生成会话失败: %w", err)
	}
	sess := &model.Session{
		ID:           id,
		OpenID:       openID,
		CreatedAt:    now,
		ExpiresAt:    now.Add(sessionTTL),
		ScopeVersion: model.CurrentAuthScopeVersion,
	}
	s.data.Sessions[id] = sess
	if err := s.save(); err != nil {
		delete(s.data.Sessions, id)
		return nil, err
	}
	cp := *sess
	return &cp, nil
}

// SessionUser 用会话 ID 解析登录用户。过期、已吊销或不在成员表中返回 nil。
func (s *Store) SessionUser(sessionID string) *model.WorkbenchUser {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	now := time.Now()
	purged := s.purgeExpiredSessionsLocked(now)
	sess := s.data.Sessions[sessionID]
	if sess == nil || sess.ScopeVersion < model.CurrentAuthScopeVersion || !now.Before(sess.ExpiresAt) {
		if sess != nil {
			delete(s.data.Sessions, sessionID)
			purged = true
		}
		if purged {
			_ = s.save()
		}
		return nil
	}
	u := s.data.Users[sess.OpenID]
	if u == nil || !model.ValidRole(u.Role) {
		delete(s.data.Sessions, sessionID)
		_ = s.save()
		return nil
	}
	if purged {
		_ = s.save()
	}
	return cloneWorkbenchUser(u)
}

// DeleteSession 吊销会话。不存在视为成功。
func (s *Store) DeleteSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Sessions == nil {
		return nil
	}
	previous, ok := s.data.Sessions[sessionID]
	if !ok {
		return nil
	}
	delete(s.data.Sessions, sessionID)
	if err := s.save(); err != nil {
		s.data.Sessions[sessionID] = previous
		return err
	}
	return nil
}
