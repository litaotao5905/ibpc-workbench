package service

import (
	"errors"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

const commPinLimit = 100

func (s *WorkbenchService) commAccounts() *storage.Store {
	if s.accountStore != nil {
		return s.accountStore
	}
	root := s.commChatRoot()
	if root.accountStore != nil {
		return root.accountStore
	}
	return root.store
}

func (s *WorkbenchService) commMembership(openID, chatID string, check func(string, string) error) (bool, error) {
	if check == nil {
		check = s.requireCommChatMember
	}
	err := check(openID, chatID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrNotChatMember) {
		return false, nil
	}
	return false, err
}

func commCandidateOK(chat feishu.ChatInfo, collab func(string) bool) bool {
	id := strings.TrimSpace(chat.ChatID)
	if id == "" || !feishu.ValidResourceID(id) || collab(id) {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(chat.ChatMode))
	kind := strings.ToLower(strings.TrimSpace(chat.ChatType))
	return mode != "p2p" && kind != "p2p"
}

func trimCommName(name string) string {
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > 80 {
		return string(runes[:80])
	}
	return name
}

func (s *WorkbenchService) userChats(openID, query string) ([]feishu.ChatInfo, error) {
	if s.cfg.Snapshot().Server.Mock || s.imService == nil {
		chats := mockCommChats()
		out := make([]feishu.ChatInfo, 0, len(chats))
		for _, chat := range chats {
			if strings.Contains(strings.ToLower(chat.Name), strings.ToLower(query)) {
				out = append(out, feishu.ChatInfo{ChatID: chat.ChatID, Name: chat.Name, ChatMode: "group"})
			}
		}
		return out, nil
	}
	im, err := s.actorIMFor(openID)
	if err != nil {
		return nil, err
	}
	return im.SearchUserChats(query)
}

// ListCommCandidates returns one page. Keyword search may include public groups;
// adding and reading a group still require personal membership.
func (s *WorkbenchService) ListCommCandidates(openID, query string) ([]model.CommChat, error) {
	chats, err := s.userChats(openID, strings.TrimSpace(query))
	if err != nil {
		return nil, err
	}
	out := make([]model.CommChat, 0, len(chats))
	seen := map[string]bool{}
	for _, chat := range chats {
		if !commCandidateOK(chat, s.isCollaborationChat) || seen[chat.ChatID] {
			continue
		}
		seen[chat.ChatID] = true
		out = append(out, model.CommChat{ChatID: chat.ChatID, Name: strings.TrimSpace(chat.Name)})
	}
	return out, nil
}

// SaveUserCommChats 按传入顺序保存此人的清单。新加的群必须是候选人；已经选过、后来退出的群可以继续留着。
func (s *WorkbenchService) SaveUserCommChats(projectID, openID string, chats []model.CommChat, check func(string, string) error) ([]model.CommChatView, error) {
	if len(chats) > commPinLimit {
		return nil, ErrCommChatID
	}
	prev := s.commAccounts().GetCommPins(projectID, openID)
	inherited := make(map[string]model.CommChat)
	if prev == nil {
		for _, chat := range s.CommChatDefaults(projectID) {
			inherited[chat.ChatID] = chat
		}
	}
	prevByID := make(map[string]model.UserCommPin, len(prev))
	for _, pin := range prev {
		prevByID[pin.ChatID] = pin
	}
	next := make([]model.UserCommPin, 0, len(chats))
	seen := map[string]bool{}
	verified := map[string]bool{}
	for _, chat := range chats {
		chat.ChatID = strings.TrimSpace(chat.ChatID)
		chat.Name = trimCommName(chat.Name)
		if chat.ChatID == "" || seen[chat.ChatID] {
			continue
		}
		if s.isCollaborationChat(chat.ChatID) {
			return nil, ErrCommChatCollab
		}
		if !feishu.ValidResourceID(chat.ChatID) {
			return nil, ErrCommChatID
		}
		seen[chat.ChatID] = true
		if old, ok := prevByID[chat.ChatID]; ok {
			if chat.Name != "" {
				old.Name = chat.Name
			}
			next = append(next, old)
			continue
		}
		if check == nil && inherited[chat.ChatID].ChatID == "" && s.cfg.Snapshot().Server.Mock {
			known := false
			for _, candidate := range mockCommChats() {
				known = known || candidate.ChatID == chat.ChatID
			}
			if !known {
				return nil, ErrNotChatMember
			}
		}
		inChat, err := s.commMembership(openID, chat.ChatID, check)
		if err != nil {
			return nil, err
		}
		if !inChat {
			return nil, ErrNotChatMember
		}
		verified[chat.ChatID] = true
		if chat.Name == "" {
			chat.Name = inherited[chat.ChatID].Name
		}
		pin := model.UserCommPin{ChatID: chat.ChatID, Name: chat.Name}
		if inherited[chat.ChatID].ChatID == "" {
			pin.ReadThrough = time.Now()
		}
		next = append(next, pin)
	}
	if err := s.commAccounts().SaveCommPins(projectID, openID, next); err != nil {
		return nil, err
	}
	for _, pin := range next {
		cache := s.commChatBucket(pin.ChatID)
		cache.Lock()
		if len(cache.messages) > 0 {
			_ = s.commAccounts().ReconcileCommUnread(pin.ChatID, cache.messages)
		}
		cache.Unlock()
	}
	return s.ListCommChats(projectID, openID, func(userID, chatID string) error {
		if verified[chatID] {
			return nil
		}
		if check != nil {
			return check(userID, chatID)
		}
		return s.requireCommChatMember(userID, chatID)
	})
}

// MarkCommChatRead 把已读位置挪到指定消息，未读改为这条之后的消息条数。仅查看文件不会调用这里。
func (s *WorkbenchService) MarkCommChatRead(projectID, openID, chatID, messageID string, check func(string, string) error) (int, error) {
	if err := s.RequireCommChat(projectID, openID, chatID, check); err != nil {
		return 0, err
	}
	cache := s.commChatBucket(chatID)
	cache.Lock()
	defer cache.Unlock()
	msg, ok := cache.messages[messageID]
	if !ok || msg.CreatedAt.IsZero() {
		return 0, ErrCommChatID
	}
	return s.commAccounts().MarkCommRead(projectID, openID, chatID, msg.CreatedAt, cache.messages)
}

// AllowCommEvent 报告这条沟通群推送能否送给这个人：清单里有、人还在群里，且不是协同群。
func (s *WorkbenchService) AllowCommEvent(projectID, openID, chatID string, check func(string, string) error) bool {
	return s.RequireCommChat(projectID, openID, chatID, check) == nil
}
