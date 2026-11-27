package service

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
)

var ErrNotChatMember = errors.New("当前账号不在项目飞书群，不能查看会话")
var ErrChatMembershipUnverified = errors.New("无法验证当前账号的飞书群成员身份，请检查个人授权或稍后重试")

const chatMemberTTL = 2 * time.Minute

type chatMemberKey struct {
	OpenID, ChatID string
	singleChat     bool
}
type chatMemberEntry struct {
	Member bool
	Until  time.Time
	Auth   [32]byte
}
type chatMemberCall struct {
	done chan struct{}
	err  error
}
type chatMemberState struct {
	sync.Mutex
	entries  map[chatMemberKey]chatMemberEntry
	inflight map[chatMemberKey]*chatMemberCall
}

// ProjectChatID resolves the configured chat for this project.
func (s *WorkbenchService) ProjectChatID() string {
	return strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupChatID)
}

// RequireChatMember validates the CURRENT user's membership in the Feishu group.
// It uses an isolated per-user client and singleflight coalescing so concurrent requests
// never queue behind unrelated users' Bitable syncs on actorMu.
func (s *WorkbenchService) RequireChatMember(openID, chatID string) error {
	return s.requireChatMember(openID, chatID, false)
}

func (s *WorkbenchService) requireCommChatMember(openID, chatID string) error {
	return s.requireChatMember(openID, chatID, true)
}

func (s *WorkbenchService) requireChatMember(openID, chatID string, singleChat bool) error {
	if s.cfg.Snapshot().Server.Mock {
		return nil
	}
	if openID == "" || chatID == "" {
		return ErrChatMembershipUnverified
	}
	auth := s.personalAuth(openID)
	if auth == nil || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return fmt.Errorf("%w: %w", ErrChatMembershipUnverified, feishu.ErrUserAuthRequired)
	}
	key := chatMemberKey{OpenID: openID, ChatID: chatID, singleChat: singleChat}
	stamp := viewerScopeAuthFingerprint(auth)
	for {
		now := time.Now()
		s.chatMembers.Lock()
		if e, ok := s.chatMembers.entries[key]; ok && e.Auth == stamp && now.Before(e.Until) {
			s.chatMembers.Unlock()
			if e.Member {
				return nil
			}
			return ErrNotChatMember
		}
		if c := s.chatMembers.inflight[key]; c != nil {
			s.chatMembers.Unlock()
			<-c.done
			return c.err
		}
		if s.chatMembers.inflight == nil {
			s.chatMembers.inflight = map[chatMemberKey]*chatMemberCall{}
		}
		call := &chatMemberCall{done: make(chan struct{})}
		s.chatMembers.inflight[key] = call
		s.chatMembers.Unlock()

		var callErr error
		actorClient, authErr := s.actorClientFor(openID)
		if authErr != nil || s.imService == nil {
			callErr = ErrChatMembershipUnverified
		} else {
			im := feishu.NewIMService(actorClient, s.cfg)
			check := im.IsInChat
			if singleChat {
				check = im.IsInChatAsUser
			}
			member, checkErr := check(chatID)
			if checkErr != nil {
				log.Printf("⚠️ 飞书群成员校验失败 (open_id=%s, chat_id=%s): %v", openID, chatID, checkErr)
				callErr = fmt.Errorf("%w: %w", ErrChatMembershipUnverified, checkErr)
			} else if !member {
				callErr = ErrNotChatMember
			}
		}

		s.chatMembers.Lock()
		delete(s.chatMembers.inflight, key)
		if callErr == nil || errors.Is(callErr, ErrNotChatMember) {
			if s.chatMembers.entries == nil {
				s.chatMembers.entries = map[chatMemberKey]chatMemberEntry{}
			}
			s.chatMembers.entries[key] = chatMemberEntry{Member: callErr == nil, Until: time.Now().Add(chatMemberTTL), Auth: stamp}
		}
		call.err = callErr
		close(call.done)
		s.chatMembers.Unlock()
		return callErr
	}
}
