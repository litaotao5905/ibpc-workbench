package service

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

const (
	senderLookupsPerBatch = 8
	senderLookupBatches   = 2
	senderResponseWait    = 600 * time.Millisecond
	senderLookupTimeout   = 3 * time.Second
)

type senderRoster struct {
	until time.Time
	done  chan struct{}
	names map[string]string
}

type senderProfileState struct {
	sync.Mutex
	inflight map[string]chan struct{}
	batches  int
	rosters  map[string]*senderRoster
}

func (s *WorkbenchService) lookupSender(id string) (string, string) {
	root := s.commChatRoot()
	var name, avatar string
	if accounts := s.commAccounts(); accounts != nil {
		if user := accounts.UserByOpenID(id); user != nil {
			name, avatar = user.Name, user.AvatarURL
		}
	}
	for _, store := range []*storage.Store{s.store, root.store} {
		if name != "" && avatar != "" {
			break
		}
		if store == nil {
			continue
		}
		if member := store.GetProjectMember(id); member != nil {
			if name == "" {
				name = member.Name
			}
			if avatar == "" {
				avatar = member.AvatarURL
			}
		}
		if avatar == "" {
			avatar = store.GetUserAvatar(id)
		}
		if store == root.store {
			break
		}
	}
	if root.store != nil && (name == "" || avatar == "") {
		p := root.store.SenderProfile(id)
		if name == "" {
			name = p.Name
		}
		if avatar == "" {
			avatar = p.Avatar
		}
	}
	return name, avatar
}

func senderNeedsProfile(kind, id, name, avatar string) bool {
	return kind == "user" && id != "" && (name == "" || name == "项目协作者" || avatar == "")
}

func (s *WorkbenchService) resolveSenderProfiles(ids []string, chatID, openID string) {
	root := s.commChatRoot()
	if len(ids) == 0 || root.imService == nil || root.client == nil || s.cfg.Snapshot().Server.Mock {
		return
	}
	state := &root.senderProfiles
	now := time.Now()
	var pending []<-chan struct{}
	var batch []string
	seen := make(map[string]bool)
	state.Lock()
	if state.inflight == nil {
		state.inflight = make(map[string]chan struct{})
		state.rosters = make(map[string]*senderRoster)
	}
	for _, id := range ids {
		if seen[id] || !strings.HasPrefix(id, "ou_") || !feishu.ValidResourceID(id) {
			continue
		}
		seen[id] = true
		if done := state.inflight[id]; done != nil {
			pending = append(pending, done)
			continue
		}
		if len(batch) >= senderLookupsPerBatch || state.batches >= senderLookupBatches {
			continue
		}
		name, avatar := s.lookupSender(id)
		cached := root.store.SenderProfile(id)
		if (name != "" && avatar != "" && cached.RetryAt.IsZero()) || now.Before(cached.RetryAt) {
			continue
		}
		done := make(chan struct{})
		state.inflight[id] = done
		batch = append(batch, id)
		pending = append(pending, done)
	}
	if len(batch) > 0 {
		state.batches++
	}
	state.Unlock()
	if len(batch) > 0 {
		go s.fetchSenderProfiles(batch, chatID, openID)
	}
	if len(pending) == 0 {
		return
	}
	timer := time.NewTimer(senderResponseWait)
	defer timer.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timer.C:
			return
		}
	}
}

func (s *WorkbenchService) fetchSenderProfiles(ids []string, chatID, openID string) {
	root := s.commChatRoot()
	state := &root.senderProfiles
	defer func() {
		state.Lock()
		defer state.Unlock()
		for _, id := range ids {
			close(state.inflight[id])
			delete(state.inflight, id)
		}
		state.batches--
	}()
	ctx, cancel := context.WithTimeout(context.Background(), senderLookupTimeout)
	defer cancel()
	tenant := root.imService.WithClient(root.client.CloneForRequest(ctx, nil))
	var actor *feishu.IMService
	if openID != "" {
		if client, err := s.actorClientFor(openID); err == nil {
			actor = s.imService.WithClient(client.CloneForRequest(ctx, client.GetUserAuth()))
		}
	}
	profiles := make([]chan storage.SenderProfile, len(ids))
	for i, id := range ids {
		profiles[i] = make(chan storage.SenderProfile, 1)
		go func(id string, result chan<- storage.SenderProfile) {
			name, avatar, _ := tenant.FetchContactUser(id)
			if actor != nil && (name == "" || avatar == "") {
				userName, userAvatar, _ := actor.FetchContactUserAsUser(id)
				if name == "" {
					name = userName
				}
				if avatar == "" {
					avatar = userAvatar
				}
			}
			result <- storage.SenderProfile{Name: name, Avatar: avatar}
		}(id, profiles[i])
	}
	updates := make(map[string]storage.SenderProfile, len(ids))
	missingName := false
	for i, id := range ids {
		profile := <-profiles[i]
		oldName, oldAvatar := s.lookupSender(id)
		if profile.Name == "" {
			profile.Name = oldName
		}
		if profile.Avatar == "" {
			profile.Avatar = oldAvatar
		}
		missingName = missingName || profile.Name == ""
		updates[id] = profile
	}
	if missingName && chatID != "" {
		s.fetchSenderRoster(ctx, chatID, tenant, actor, updates)
	}
	now := time.Now()
	for id, profile := range updates {
		ttl := 15 * time.Minute
		if profile.Name != "" || profile.Avatar != "" {
			ttl = time.Hour
		}
		if profile.Name != "" && profile.Avatar != "" {
			ttl = 24 * time.Hour
		}
		profile.RetryAt = now.Add(ttl)
		updates[id] = profile
	}
	if err := root.store.SaveSenderProfiles(updates); err != nil {
		log.Printf("保存飞书人员资料缓存失败: %v", err)
	}
}

func (s *WorkbenchService) fetchSenderRoster(ctx context.Context, chatID string, tenant, actor *feishu.IMService, updates map[string]storage.SenderProfile) {
	root := s.commChatRoot()
	state := &root.senderProfiles
	state.Lock()
	roster := state.rosters[chatID]
	if roster == nil || !time.Now().Before(roster.until) {
		for id, old := range state.rosters {
			if time.Now().After(old.until) {
				delete(state.rosters, id)
			}
		}
		roster = &senderRoster{until: time.Now().Add(15 * time.Minute), done: make(chan struct{})}
		state.rosters[chatID] = roster
		state.Unlock()
		var members []feishu.ChatMember
		if actor != nil {
			members, _ = actor.ListChatMembersAsUser(chatID)
		} else {
			members, _ = tenant.ListChatMembersAsTenant(chatID)
		}
		roster.names = make(map[string]string, len(members))
		for _, member := range members {
			roster.names[member.OpenID] = member.Name
		}
		close(roster.done)
	} else {
		state.Unlock()
		select {
		case <-roster.done:
		case <-ctx.Done():
			return
		}
	}
	for id, profile := range updates {
		if profile.Name == "" {
			profile.Name = roster.names[id]
			updates[id] = profile
		}
	}
}

func (s *WorkbenchService) backfillConversationSenders(conv *model.Conversation, openID string, messages []*model.Message, resolve bool) {
	ids := make([]string, 0)
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m != nil && senderNeedsProfile(m.SenderType, m.SenderID, m.SenderName, m.SenderAvatar) {
			ids = append(ids, m.SenderID)
		}
	}
	if resolve {
		chatID := conv.ChatID
		if chatID == "" {
			chatID = s.ProjectChatID()
		}
		s.resolveSenderProfiles(ids, chatID, openID)
	}
	updates := make(map[string]storage.SenderProfile)
	for _, m := range messages {
		if m == nil || !senderNeedsProfile(m.SenderType, m.SenderID, m.SenderName, m.SenderAvatar) {
			continue
		}
		name, avatar := s.lookupSender(m.SenderID)
		if name != "" && (m.SenderName == "" || m.SenderName == "项目协作者") {
			m.SenderName = name
			updates[m.SenderID] = storage.SenderProfile{Name: name, Avatar: avatar}
		}
		if avatar != "" && m.SenderAvatar == "" {
			m.SenderAvatar = avatar
			updates[m.SenderID] = storage.SenderProfile{Name: name, Avatar: avatar}
		}
	}
	if len(updates) > 0 {
		if err := s.store.BackfillMessageSenders(conv.ID, updates); err != nil {
			log.Printf("回填会话发送者资料失败: %v", err)
		}
	}
}

func (s *WorkbenchService) backfillCommSenders(cache *commChatCache, chatID, openID string, messages []model.CommChatMessage) {
	var ids []string
	for _, m := range messages {
		if senderNeedsProfile(m.SenderType, m.SenderID, m.SenderName, m.SenderAvatar) {
			ids = append(ids, m.SenderID)
		}
	}
	s.resolveSenderProfiles(ids, chatID, openID)
	if len(ids) == 0 {
		return
	}
	cache.Lock()
	defer cache.Unlock()
	for i := range messages {
		m := &messages[i]
		if !senderNeedsProfile(m.SenderType, m.SenderID, m.SenderName, m.SenderAvatar) {
			continue
		}
		name, avatar := s.lookupSender(m.SenderID)
		if name != "" && (m.SenderName == "" || m.SenderName == "项目协作者") {
			m.SenderName = name
		}
		if avatar != "" && m.SenderAvatar == "" {
			m.SenderAvatar = avatar
		}
		if current, ok := cache.messages[m.MessageID]; ok && current.SenderID == m.SenderID {
			if current.SenderName == "" || current.SenderName == "项目协作者" {
				current.SenderName = m.SenderName
			}
			if current.SenderAvatar == "" {
				current.SenderAvatar = m.SenderAvatar
			}
			cache.messages[m.MessageID] = current
		}
	}
}

// BackfillConversationCreators resolves the people shown on the visible topic list.
func (s *WorkbenchService) BackfillConversationCreators(convs []*model.Conversation, openID string) {
	var ids []string
	for _, conv := range convs {
		if conv != nil && senderNeedsProfile("user", conv.CreatorID, conv.CreatorName, conv.CreatorAvatar) {
			ids = append(ids, conv.CreatorID)
		}
	}
	s.resolveSenderProfiles(ids, s.ProjectChatID(), openID)
	updates := make(map[string]*model.Conversation)
	for _, conv := range convs {
		if conv == nil || !senderNeedsProfile("user", conv.CreatorID, conv.CreatorName, conv.CreatorAvatar) {
			continue
		}
		name, avatar := s.lookupSender(conv.CreatorID)
		if fillConversationCreator(conv, name, avatar) {
			updates[conv.ID] = conv
		}
	}
	if len(updates) == 0 {
		return
	}
	if err := s.store.BatchConversations(func(batch *storage.ConversationBatch) {
		for id, updated := range updates {
			if conv := batch.Get(id); conv != nil && conv.CreatorID == updated.CreatorID {
				if fillConversationCreator(conv, updated.CreatorName, updated.CreatorAvatar) {
					batch.MarkChanged()
				}
			}
		}
	}); err != nil {
		log.Printf("回填话题发起人资料失败: %v", err)
	}
}

func fillConversationCreator(conv *model.Conversation, name, avatar string) bool {
	changed := false
	if name != "" && name != "项目协作者" && (conv.CreatorName == "" || conv.CreatorName == "项目协作者") {
		conv.CreatorName = name
		changed = true
	}
	if avatar != "" && conv.CreatorAvatar == "" {
		conv.CreatorAvatar = avatar
		changed = true
	}
	return changed
}
