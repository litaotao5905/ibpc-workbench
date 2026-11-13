package service

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"ibpc-workbench/model"
)

const (
	// actorLockWarn 令牌锁排队 / 占用超过该时长时打告警日志：这把锁一旦被某个请求长时间占住，
	// 所有要走飞书接口的请求（含登录回调）都会一起排队，日志里要能一眼看出来。
	actorLockWarn = 20 * time.Second
	// actorLockWait 登录换票排队上限。超时直接返回友好错误，不能让浏览器一直停在授权页。
	actorLockWait = 15 * time.Second
)

// ErrMockLoginDisabled 非离线模拟模式时拒绝本地模拟登录。
var ErrMockLoginDisabled = errors.New("离线模拟登录未开启")

// LoginDeniedError 飞书身份有效，但 open_id 不在成员表中。Unwrap 为 model.ErrNotMember。
type LoginDeniedError struct {
	OpenID string
	Name   string
}

func (e *LoginDeniedError) Error() string { return model.ErrNotMember.Error() }

func (e *LoginDeniedError) Unwrap() error { return model.ErrNotMember }

// WithActor 在持有 actorMu 期间把飞书客户端切到该 open_id 的个人令牌，并执行 fn。
// 请求处理与后台续期都走这把锁，避免并发用户互相覆盖 user_access_token。
// 注意：sync.Mutex 不可重入，fn 内（含其调用的 service 方法）不得再调 WithActor 或直接 s.actorMu.Lock()，
// 否则同一 goroutine 二次加锁会把整把锁永久占死，所有飞书请求（含登录回调）一起挂住。
func (s *WorkbenchService) WithActor(openID string, fn func()) {
	start := time.Now()
	s.actorMu.Lock()
	if waited := time.Since(start); waited > actorLockWarn {
		log.Printf("⚠️ 等待飞书令牌锁 %.0f 秒（有请求长时间占用同一把锁，open_id=%s）", waited.Seconds(), openID)
	}
	defer func() {
		if held := time.Since(start); held > actorLockWarn {
			log.Printf("⚠️ 飞书令牌锁被占用 %.0f 秒（open_id=%s）", held.Seconds(), openID)
		}
		s.actorMu.Unlock()
	}()
	s.activateLocked(openID)
	prev := s.actorOpenID
	s.actorOpenID = openID
	defer func() { s.actorOpenID = prev }()
	fn()
}

// activateLocked 按 open_id 装载个人令牌。调用方须持有 actorMu。
// 令牌未变化时不调用 SetUserAuth，以免冲掉刷新失败冷却。
func (s *WorkbenchService) activateLocked(openID string) {
	next := s.tokenForLocked(openID)
	cur := s.client.GetUserAuth()
	if samePersonalAuth(cur, next) {
		return
	}
	s.client.SetUserAuth(next)
}

func (s *WorkbenchService) tokenForLocked(openID string) *model.FeishuUserAuth {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil
	}
	if a := s.store.GetUserAuthByOpenID(openID); a != nil {
		return a
	}
	// 旧数据只有一条没有 open_id 的个人令牌（单用户时代遗留）：它属于当时唯一的用户，即种子管理员，
	// 不能再给其他人使用，否则别人会以管理员的身份发消息。
	legacy := s.store.GetUserAuth()
	if legacy != nil && legacy.OpenID == "" && openID == model.SeedAdminOpenID {
		return legacy
	}
	if legacy != nil && legacy.OpenID == openID {
		return legacy
	}
	return nil
}

func samePersonalAuth(a, b *model.FeishuUserAuth) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.OpenID == b.OpenID && a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken && a.ExpiresAt.Equal(b.ExpiresAt)
}

func (s *WorkbenchService) persistPersonalAuth(auth *model.FeishuUserAuth) error {
	if err := s.store.SaveUserAuth(auth); err != nil {
		log.Printf("⚠️ 保存个人授权信息失败: %v", err)
		return err
	}
	openID := ""
	if auth != nil {
		openID = auth.OpenID
	}
	go func() {
		s.actorMu.Lock()
		defer s.actorMu.Unlock()
		if openID != "" {
			s.activateLocked(openID)
		}
		count, syncErr := s.SyncFromBitable(false, true)
		if syncErr != nil {
			log.Printf("⚠️ 个人授权后同步多维表格失败: %v", syncErr)
		} else {
			log.Printf("✅ 个人授权后成功同步多维表格: 已加载 %d 项开发项", count)
		}
	}()
	return nil
}

// CompleteLogin 用授权码完成工作台登录：换票、校验成员名单、保存该用户的个人令牌并签发会话。
// 不在名单中的飞书用户不会留下令牌。
func (s *WorkbenchService) CompleteLogin(code, redirectURI string) (*model.WorkbenchUser, *model.Session, error) {
	// 换票要拿令牌锁。锁被别的请求占着时最多等 actorLockWait，超过就报错返回，
	// 不能让用户在飞书授权完一直停在空白页/授权页。
	deadline := time.Now().Add(actorLockWait)
	for !s.actorMu.TryLock() {
		if time.Now().After(deadline) {
			return nil, nil, fmt.Errorf("系统繁忙（飞书令牌锁被占用超过 %d 秒），请稍后重新登录", int(actorLockWait.Seconds()))
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer s.actorMu.Unlock()
	prev := s.client.GetUserAuth()
	auth, err := s.client.ExchangeOAuthCode(code, redirectURI)
	if err != nil {
		return nil, nil, err
	}
	if auth == nil || strings.TrimSpace(auth.OpenID) == "" {
		s.client.SetUserAuth(prev)
		return nil, nil, fmt.Errorf("飞书未返回 open_id，无法登录")
	}
	user, err := s.store.AdmitOAuthUser(auth)
	if err != nil {
		s.client.SetUserAuth(prev)
		if errors.Is(err, model.ErrNotMember) {
			return nil, nil, &LoginDeniedError{OpenID: auth.OpenID, Name: auth.Name}
		}
		return nil, nil, err
	}
	if err := s.persistPersonalAuth(auth); err != nil {
		return nil, nil, err
	}
	sess, err := s.store.CreateSession(user.OpenID)
	if err != nil {
		return nil, nil, err
	}
	log.Printf("登录成功: %s (%s) role=%s", user.Name, user.OpenID, user.Role)
	return user, sess, nil
}

// BindOAuthCode 把 OAuth 换到的个人令牌绑到当前登录用户。expectedOpenID 非空时必须一致。
// 调用方若已持有 actorMu（HTTP 请求中间件），不要再套 WithActor。
func (s *WorkbenchService) BindOAuthCode(expectedOpenID, code, redirectURI string) (*model.FeishuUserAuth, error) {
	prev := s.client.GetUserAuth()
	auth, err := s.client.ExchangeOAuthCode(code, redirectURI)
	if err != nil {
		return nil, err
	}
	if auth == nil || strings.TrimSpace(auth.OpenID) == "" {
		s.client.SetUserAuth(prev)
		return nil, fmt.Errorf("飞书未返回 open_id，无法绑定个人身份")
	}
	if expectedOpenID != "" && auth.OpenID != expectedOpenID {
		s.client.SetUserAuth(prev)
		return nil, fmt.Errorf("授权的飞书账号与当前登录用户不一致")
	}
	if err := s.persistPersonalAuth(auth); err != nil {
		return nil, err
	}
	return auth, nil
}

// ExchangeOAuthCode 换取个人身份凭据并保存（不校验是否等于某个登录用户）。
func (s *WorkbenchService) ExchangeOAuthCode(code, redirectURI string) (*model.FeishuUserAuth, error) {
	return s.BindOAuthCode("", code, redirectURI)
}

// VerifyAndSaveManualTokenFor 校验手动粘贴的 user_access_token。
// expectedOpenID 非空时，令牌所属用户必须是当前登录用户。
func (s *WorkbenchService) VerifyAndSaveManualTokenFor(expectedOpenID, token string) (*model.FeishuUserAuth, error) {
	prev := s.client.GetUserAuth()
	auth, err := s.client.VerifyManualToken(token)
	if err != nil {
		return nil, err
	}
	if auth == nil || strings.TrimSpace(auth.OpenID) == "" {
		s.client.SetUserAuth(prev)
		return nil, fmt.Errorf("个人令牌未返回 open_id，无法绑定")
	}
	if expectedOpenID != "" && auth.OpenID != expectedOpenID {
		s.client.SetUserAuth(prev)
		return nil, fmt.Errorf("令牌所属用户与当前登录用户不一致")
	}
	if err := s.persistPersonalAuth(auth); err != nil {
		return nil, err
	}
	return auth, nil
}

// VerifyAndSaveManualToken 校验并绑定个人令牌（不校验登录用户）。
func (s *WorkbenchService) VerifyAndSaveManualToken(token string) (*model.FeishuUserAuth, error) {
	return s.VerifyAndSaveManualTokenFor("", token)
}

// ClearUserAuth 只解除登录人自己的个人授权，不影响其他任何人的令牌。
// 旧实现按「客户端当前装载的令牌」决定删谁；登录人自己没有令牌时还会回落去清旧版单槽，
// 结果没做过授权的成员点一下「解除授权」，就把管理员的令牌删掉了。
func (s *WorkbenchService) ClearUserAuth(openID string) error {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return ErrNoActor
	}
	if cur := s.client.GetUserAuth(); cur != nil && (cur.OpenID == openID || cur.OpenID == "") {
		s.client.SetUserAuth(nil)
	}
	return s.store.DeleteUserAuth(openID)
}

// KeepPersonalAuthsFresh 轮流续期每个用户的个人令牌。无任何授权时与单用户保活一样返回 nil。
func (s *WorkbenchService) KeepPersonalAuthsFresh() error {
	s.actorMu.Lock()
	defer s.actorMu.Unlock()
	list := s.store.ListUserAuths()
	if len(list) == 0 {
		return s.client.KeepUserAuthFresh()
	}
	var first error
	for _, a := range list {
		s.client.SetUserAuth(a)
		if err := s.client.KeepUserAuthFresh(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// MockLogin 离线模式下以种子管理员建立会话，便于没有飞书回调时使用控制台。
func (s *WorkbenchService) MockLogin() (*model.WorkbenchUser, *model.Session, error) {
	if !s.cfg.Snapshot().Server.Mock {
		return nil, nil, ErrMockLoginDisabled
	}
	u := s.store.UserByOpenID(model.SeedAdminOpenID)
	if u == nil {
		return nil, nil, fmt.Errorf("种子管理员不存在")
	}
	sess, err := s.store.CreateSession(u.OpenID)
	if err != nil {
		return nil, nil, err
	}
	return u, sess, nil
}

// SessionUser 解析会话对应的登录用户。
func (s *WorkbenchService) SessionUser(sessionID string) *model.WorkbenchUser {
	return s.store.SessionUser(sessionID)
}

// DeleteSession 吊销登录会话。
func (s *WorkbenchService) DeleteSession(sessionID string) error {
	return s.store.DeleteSession(sessionID)
}

// CreateSession 为测试或登录流程签发会话。open_id 必须已是成员。
func (s *WorkbenchService) CreateSession(openID string) (*model.Session, error) {
	return s.store.CreateSession(openID)
}

// ListWorkbenchUsers 成员列表。
func (s *WorkbenchService) ListWorkbenchUsers() []*model.WorkbenchUser {
	return s.store.ListWorkbenchUsers()
}

// UpsertWorkbenchUser 新增或调整成员角色。
func (s *WorkbenchService) UpsertWorkbenchUser(openID, name, role string) (*model.WorkbenchUser, error) {
	return s.store.UpsertWorkbenchUser(openID, name, role)
}

// RemoveWorkbenchUser 移除成员。
func (s *WorkbenchService) RemoveWorkbenchUser(openID string) error {
	return s.store.RemoveWorkbenchUser(openID)
}
