package service

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// WorkbenchEvent 仅通知客户端从原有鉴权接口重新读取缓存。
type WorkbenchEvent struct {
	Type      string `json:"-"`
	ProjectID string `json:"project_id"`
	ConvID    string `json:"conv_id"`
	MsgID     string `json:"msg_id"`
	ChatID    string `json:"-"`
}

type workbenchEvents struct {
	mu          sync.Mutex
	ready       bool
	closed      bool
	subscribers map[chan WorkbenchEvent]struct{}
}

func (b *workbenchEvents) publish(event WorkbenchEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.publishLocked(event)
}

func (b *workbenchEvents) publishLocked(event WorkbenchEvent) {
	for ch := range b.subscribers {
		select {
		case ch <- event:
		default:
			// 断开慢订阅者，浏览器重连后重新对齐当前会话和列表。
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

func (s *WorkbenchService) eventHub() *workbenchEvents {
	if s.rootService != nil {
		return &s.rootService.events
	}
	return &s.events
}

func (s *WorkbenchService) SubscribeEvents() (<-chan WorkbenchEvent, func()) {
	b := s.eventHub()
	ch := make(chan WorkbenchEvent, 32)
	b.mu.Lock()
	if b.subscribers == nil {
		b.subscribers = make(map[chan WorkbenchEvent]struct{})
	}
	if b.closed {
		close(ch)
	} else {
		b.subscribers[ch] = struct{}{}
	}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subscribers, ch)
		b.mu.Unlock()
	}
}

// CloseEventStreams 在 HTTP 服务退出时关闭所有 SSE 订阅。
func (s *WorkbenchService) CloseEventStreams() {
	b := s.eventHub()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for ch := range b.subscribers {
		delete(b.subscribers, ch)
		close(ch)
	}
}

func (s *WorkbenchService) EventWSReady() bool {
	b := s.eventHub()
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ready
}

func (s *WorkbenchService) setEventWSReady(ready bool) {
	b := s.eventHub()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ready != ready {
		b.ready = ready
		b.publishLocked(WorkbenchEvent{Type: "status"})
	}
}

// StartFeishuEvents 启动应用的飞书长连接。事件入队后由后台处理，避免等待存储或详情补拉。
func (s *WorkbenchService) StartFeishuEvents(ctx context.Context) {
	snap := s.cfg.Snapshot()
	if snap.Server.Mock || !snap.Feishu.EventWSEnabled || snap.Feishu.AppID == "" || snap.Feishu.AppSecret == "" {
		return
	}
	incoming := make(chan feishu.ReceivedMessage, 256)
	details := make(chan feishu.ReceivedMessage, 64)
	for i := 0; i < 2; i++ {
		go func() {
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case event := <-details:
					s.handleFeishuMessage(event)
				}
			}
		}()
	}
	go func() {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case event := <-incoming:
				if event.NeedsFetch() {
					select {
					case details <- event:
					default:
						log.Printf("⚠️ 飞书事件详情队列已满 (消息 %s)，由话题同步补齐", event.MessageID)
					}
				} else {
					s.handleFeishuMessage(event)
				}
			}
		}
	}()
	go func() {
		err := feishu.ListenMessageEvents(ctx, snap.Feishu, s.setEventWSReady, func(event feishu.ReceivedMessage) error {
			select {
			case incoming <- event:
				return nil
			default:
				return fmt.Errorf("飞书消息事件队列已满 (消息 %s)", event.MessageID)
			}
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("⚠️ 飞书消息长连接停止: %v", err)
		}
	}()
}

func (s *WorkbenchService) handleFeishuMessage(event feishu.ReceivedMessage) {
	if s.ProjectChatID() == event.ChatID {
		s.applyFeishuMessage(event)
	}
	for _, p := range s.ListProjects() {
		if p.ID == "default" || p.GroupChatID != event.ChatID {
			continue
		}
		project, _, err := s.ProjectService(p.ID)
		if err != nil {
			log.Printf("⚠️ 处理飞书消息时加载项目 %s 失败: %v", p.ID, err)
			continue
		}
		project.applyFeishuMessage(event)
	}
	s.applyCommChatEvent(event)
}

func (s *WorkbenchService) applyFeishuMessage(event feishu.ReceivedMessage) {
	conv := s.store.GetConversationByRootID(event.RootID)
	if conv == nil {
		conv = s.store.GetConversationByThreadID(event.ThreadID)
	}
	if conv != nil && (conv.ChatID == "" || conv.ChatID == event.ChatID) {
		message, err := s.imService.ParseReceivedMessage(event)
		if err != nil {
			log.Printf("⚠️ 补拉飞书消息失败 (会话 %s): %v", conv.ID, err)
			return
		}
		s.mergeRemoteMessages(conv, []*model.Message{message}, true)
		refreshed := s.refreshActiveBotCards(conv.ID, map[string]bool{event.MessageID: true}, s.imService.FetchMessageByIDAsBot)
		if len(refreshed) > 0 {
			s.mergeRemoteMessages(conv, refreshed, true)
		}
		return
	}
	if event.ParentID == "" && (event.RootID == "" || event.RootID == event.MessageID) {
		// 下次取列表时立即发现新话题，即使上一轮同步仍在节流期内。
		s.topicMu.Lock()
		s.topicDirty = true
		s.topicMu.Unlock()
		s.publishEvent("conv_list", event.ChatID, "", event.MessageID)
	}
}

// IsActiveBotStatusCard 判断机器人卡片是否仍处于运行或等待状态。
func IsActiveBotStatusCard(msg *model.Message) bool {
	if msg == nil || msg.SenderType != "bot" || (msg.MsgType != "interactive" && !msg.IsCard) {
		return false
	}
	for _, status := range []string{"运行结束", "运行出错", "已停止"} {
		if strings.Contains(msg.Content, status) {
			return false
		}
	}
	for _, status := range []string{"运行中", "排队", "已收到", "启动中", "停止中", "等待后台任务"} {
		if strings.Contains(msg.Content, status) {
			return true
		}
	}
	return false
}

func (s *WorkbenchService) refreshActiveBotCards(convID string, seen map[string]bool, fetch func(string) (*model.Message, error)) []*model.Message {
	msgs := s.store.GetMessagesByConversationID(convID)
	cutoff := time.Now().Add(-15 * time.Minute)
	var refreshed []*model.Message
	attempts := 0
	for i := len(msgs) - 1; i >= max(0, len(msgs)-10) && attempts < 3; i-- {
		card := msgs[i]
		if !IsActiveBotStatusCard(card) || card.CreatedAt.Before(cutoff) || card.FeishuMsgID == "" || seen[card.FeishuMsgID] {
			continue
		}
		seen[card.FeishuMsgID] = true
		attempts++
		msg, err := fetch(card.FeishuMsgID)
		if err != nil {
			log.Printf("⚠️ 刷新机器人状态卡失败 (会话 %s, 消息 %s): %v", convID, card.FeishuMsgID, err)
			continue
		}
		if msg != nil {
			refreshed = append(refreshed, msg)
		}
	}
	return refreshed
}

func (s *WorkbenchService) mergeRemoteMessages(conv *model.Conversation, messages []*model.Message, fromEvent bool) {
	for _, message := range messages {
		if message != nil {
			message.ConversationID = conv.ID
			message.TaskCode = conv.TaskCode
		}
	}
	// 合并前记录已有飞书消息 ID，合并落盘后再对真正新增的消息做 @ 唤醒（避免在 store 写锁内嵌套加锁）。
	known := s.knownFeishuMsgIDs(conv.ID)
	_, changedID, err := s.store.MergeConversationMessagesWithChange(conv.ID, messages, fromEvent)
	if err != nil {
		log.Printf("⚠️ 合并飞书话题消息失败 (会话 %s): %v", conv.ID, err)
		return
	}
	chatID := conv.ChatID
	if chatID == "" {
		chatID = s.ProjectChatID()
	}
	awakened := false
	for _, message := range messages {
		if message == nil {
			continue
		}
		id := message.FeishuMsgID
		if id == "" {
			id = message.ID
		}
		if id == "" || known[id] {
			continue
		}
		known[id] = true
		if len(s.store.UnarchiveOnMention(conv.ID, message.SenderID, message.SenderName, message.Content, message.MentionOpenIDs)) > 0 {
			awakened = true
		}
	}
	if changedID != "" {
		s.publishEvent("message", chatID, conv.ID, changedID)
	}
	if awakened {
		s.publishEvent("conv_list", chatID, conv.ID, "")
	}
}

func (s *WorkbenchService) knownFeishuMsgIDs(convID string) map[string]bool {
	msgs := s.store.GetMessagesByConversationID(convID)
	out := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if m.FeishuMsgID != "" {
			out[m.FeishuMsgID] = true
		}
		if m.ID != "" {
			out[m.ID] = true
		}
	}
	return out
}

func (s *WorkbenchService) publishEvent(kind, chatID, convID, msgID string) {
	projectID := s.projectID
	if projectID == "" {
		projectID = "default"
	}
	s.eventHub().publish(WorkbenchEvent{Type: kind, ProjectID: projectID, ConvID: convID, MsgID: msgID, ChatID: chatID})
}

func (s *WorkbenchService) applyCommChatEvent(event feishu.ReceivedMessage) {
	// 长连接会收到机器人可见的全部群消息。协同群在这里直接丢掉，不缓存、不推送、不回拉。
	if event.ChatID == "" || !feishu.ValidResourceID(event.MessageID) || s.isCollaborationChat(event.ChatID) {
		return
	}
	projects := make(map[string]bool)
	for _, pid := range s.commAccounts().CommPinProjects(event.ChatID) {
		projects[pid] = true
	}
	for _, project := range s.ListProjects() {
		for _, chat := range project.CommChats {
			if chat.ChatID == event.ChatID {
				projects[project.ID] = true
				break
			}
		}
	}
	if len(projects) == 0 {
		return
	}
	msg, err := s.imService.ParseReceivedMessage(event)
	if err != nil {
		log.Printf("⚠️ 补拉沟通群消息失败 (%s): %v", event.MessageID, err)
		return
	}
	message := feishu.NewCommChatMessage(event.ChatID, msg)
	cache := s.commChatBucket(event.ChatID)
	cache.Lock()
	cache.merge(event.ChatID, []model.CommChatMessage{message})
	err = s.commAccounts().ReconcileCommUnread(event.ChatID, cache.messages)
	cache.Unlock()
	if err != nil {
		log.Printf("⚠️ 保存沟通群未读失败 (%s): %v", event.ChatID, err)
	}
	for pid := range projects {
		s.eventHub().publish(WorkbenchEvent{Type: "comm_message", ProjectID: pid, ChatID: event.ChatID, MsgID: event.MessageID})
	}
}
