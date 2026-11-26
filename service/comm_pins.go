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
		check = s.RequireChatMember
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

func (s *WorkbenchService) userChats(openID string) ([]feishu.ChatInfo, error) {
	if s.cfg.Snapshot().Server.Mock || s.imService == nil {
		chats := mockCommChats()
		out := make([]feishu.ChatInfo, 0, len(chats))
		for _, chat := range chats {
			out = append(out, feishu.ChatInfo{ChatID: chat.ChatID, Name: chat.Name, ChatMode: "group"})
		}
		return out, nil
	}
	im, err := s.actorIMFor(openID)
	if err != nil {
		return nil, err
	}
	return im.ListChats()
}

// ListCommCandidates 只包含这个人当前还在的飞书群。单聊和研发协同群不出现。
func (s *WorkbenchService) ListCommCandidates(openID string, check func(string, string) error) ([]model.CommChat, error) {
	chats, err := s.userChats(openID)
	if err != nil {
		return nil, err
	}
	out := make([]model.CommChat, 0, len(chats))
	seen := map[string]bool{}
	for _, chat := range chats {
		if !commCandidateOK(chat, s.isCollaborationChat) || seen[chat.ChatID] {
			continue
		}
		inChat, err := s.commMembership(openID, chat.ChatID, check)
		if err != nil {
			return nil, err
		}
		if !inChat {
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
	prevByID := make(map[string]model.UserCommPin, len(prev))
	for _, pin := range prev {
		prevByID[pin.ChatID] = pin
	}
	var allowed map[string]model.CommChat
	next := make([]model.UserCommPin, 0, len(chats))
	seen := map[string]bool{}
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
		if allowed == nil {
			candidates, err := s.ListCommCandidates(openID, check)
			if err != nil {
				return nil, err
			}
			allowed = make(map[string]model.CommChat, len(candidates))
			for _, item := range candidates {
				allowed[item.ChatID] = item
			}
		}
		item, ok := allowed[chat.ChatID]
		if !ok {
			return nil, ErrNotChatMember
		}
		if chat.Name == "" {
			chat.Name = item.Name
		}
		next = append(next, model.UserCommPin{ChatID: chat.ChatID, Name: chat.Name, ReadThrough: time.Now()})
	}
	if err := s.commAccounts().SaveCommPins(projectID, openID, next); err != nil {
		return nil, err
	}
	return s.ListCommChats(projectID, openID, check)
}

// MarkCommChatRead 把已读位置挪到指定消息，未读改为这条之后的消息条数。仅查看文件不会调用这里。
func (s *WorkbenchService) MarkCommChatRead(projectID, openID, chatID, messageID string, check func(string, string) error) (int, error) {
	if err := s.RequireCommChat(projectID, openID, chatID, check); err != nil {
		return 0, err
	}
	pins := s.commAccounts().GetCommPins(projectID, openID)
	cache := s.commChatBucket(chatID)
	cache.Lock()
	through := time.Time{}
	if messageID != "" {
		if msg, ok := cache.messages[messageID]; ok {
			through = msg.CreatedAt
		}
	}
	if through.IsZero() {
		for _, msg := range cache.messages {
			if msg.CreatedAt.After(through) {
				through = msg.CreatedAt
			}
		}
	}
	if through.IsZero() {
		through = time.Now()
	}
	unread := 0
	for _, msg := range cache.messages {
		if msg.ChatID == chatID && msg.CreatedAt.After(through) {
			unread++
		}
	}
	cache.Unlock()
	for i := range pins {
		if pins[i].ChatID != chatID {
			continue
		}
		pins[i].ReadThrough = through
		pins[i].Unread = unread
	}
	if err := s.commAccounts().SaveCommPins(projectID, openID, pins); err != nil {
		return 0, err
	}
	return unread, nil
}

// AllowCommEvent 报告这条沟通群推送能否送给这个人：清单里有、人还在群里，且不是协同群。
func (s *WorkbenchService) AllowCommEvent(projectID, openID, chatID string, check func(string, string) error) bool {
	if s.isCollaborationChat(chatID) || !s.commAccounts().HasCommPin(projectID, openID, chatID) {
		return false
	}
	if check == nil {
		check = s.RequireChatMember
	}
	return check(openID, chatID) == nil
}
