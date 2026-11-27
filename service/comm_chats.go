package service

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

var ErrCommChatNotFound = errors.New("该群不在你的沟通群清单里")
var ErrCommChatCollab = errors.New("呆呆鸟协同群不能加入沟通群")
var ErrCommChatID = errors.New("沟通群 ID 无效")

const (
	commChatPageSize     = 50
	commChatFileTarget   = 20
	commChatExtraPages   = 5
	commChatSyncInterval = 30 * time.Second
)

type commChatCache struct {
	sync.Mutex
	messages    map[string]model.CommChatMessage
	historyIDs  map[string]bool
	loadedPages int
	headID      string
	nextCursor  string
	hasMore     bool
	lastSync    time.Time
}

type CommChatPage struct {
	Messages   []model.CommChatMessage `json:"messages"`
	NextCursor string                  `json:"next_cursor"`
	HasMore    bool                    `json:"has_more"`
	Unread     int                     `json:"unread"`
}

func (s *WorkbenchService) commChatRoot() *WorkbenchService {
	if s.rootService != nil {
		return s.rootService
	}
	return s
}

func (s *WorkbenchService) commChatBucket(chatID string) *commChatCache {
	buckets := &s.commChatRoot().commChats
	if bucket, ok := buckets.Load(chatID); ok {
		return bucket.(*commChatCache)
	}
	bucket, _ := buckets.LoadOrStore(chatID, &commChatCache{messages: make(map[string]model.CommChatMessage)})
	return bucket.(*commChatCache)
}

// RequireCommChat 核实群在当前清单内，且当前账号仍是群成员。
// 呆呆鸟协同群直接拒绝，并且不会为了拒绝它去拉消息。
func (s *WorkbenchService) RequireCommChat(projectID, openID, chatID string, check func(string, string) error) error {
	if strings.TrimSpace(chatID) == "" || s.isCollaborationChat(chatID) {
		return ErrCommChatNotFound
	}
	if check == nil {
		check = s.requireCommChatMember
	}
	pins := s.commAccounts().GetCommPins(projectID, openID)
	for _, pin := range pins {
		if pin.ChatID == chatID {
			return check(openID, chatID)
		}
	}
	if pins == nil {
		for _, chat := range s.CommChatDefaults(projectID) {
			if chat.ChatID == chatID {
				return check(openID, chatID)
			}
		}
	}
	return ErrCommChatNotFound
}

func (s *WorkbenchService) CommChatDefaults(projectID string) []model.CommChat {
	out := []model.CommChat{}
	root := s.commChatRoot()
	if root.projectStore != nil {
		if project := root.GetProject(projectID); project != nil {
			for _, chat := range project.CommChats {
				if feishu.ValidResourceID(chat.ChatID) && !s.isCollaborationChat(chat.ChatID) {
					out = append(out, chat)
				}
			}
		}
	}
	return out
}

func (s *WorkbenchService) ListCommChats(projectID, openID string, check func(string, string) error) ([]model.CommChatView, error) {
	pins := s.commAccounts().GetCommPins(projectID, openID)
	inherited := pins == nil
	if inherited {
		for _, chat := range s.CommChatDefaults(projectID) {
			pins = append(pins, model.UserCommPin{ChatID: chat.ChatID, Name: chat.Name})
		}
	}
	out := make([]model.CommChatView, 0, len(pins))
	for _, pin := range pins {
		if s.isCollaborationChat(pin.ChatID) {
			continue
		}
		inChat, err := s.commMembership(openID, pin.ChatID, check)
		if err != nil {
			return nil, err
		}
		if inherited && !inChat {
			continue
		}
		unread := 0
		if inChat {
			unread = s.CommChatUnread(projectID, openID, pin.ChatID)
		}
		out = append(out, model.CommChatView{ChatID: pin.ChatID, Name: pin.Name, InChat: inChat, Unread: unread})
	}
	return out, nil
}

func (s *WorkbenchService) CommChatUnread(projectID, openID, chatID string) int {
	cache := s.commChatBucket(chatID)
	cache.Lock()
	defer cache.Unlock()
	pins := s.commAccounts().GetCommPins(projectID, openID)
	for _, pin := range pins {
		if pin.ChatID == chatID {
			return pin.Unread
		}
	}
	if pins == nil {
		through := s.commAccounts().DefaultCommRead(projectID, openID, chatID)
		return storage.CountCommUnread(cache.messages, through)
	}
	return 0
}

func (s *WorkbenchService) RefreshCommChat(chatID string, force bool, actor ...string) error {
	c := s.commChatBucket(chatID)
	c.Lock()
	defer c.Unlock()
	if force || time.Since(c.lastSync) > commChatSyncInterval {
		return s.syncCommChatHead(c, chatID, actor, force)
	}
	return nil
}

func (s *WorkbenchService) fetchCommChatPage(chatID, cursor string, actor []string) ([]model.CommChatMessage, bool, string, error) {
	if s.cfg.Snapshot().Server.Mock {
		if cursor != "" {
			return nil, false, "", nil
		}
		return mockCommMessages(chatID), false, "", nil
	}
	if len(actor) > 0 {
		im, err := s.actorIMFor(actor[0])
		if err != nil {
			return nil, false, "", err
		}
		return im.FetchChatMessagesAsUser(chatID, cursor, commChatPageSize)
	}
	return s.commChatRoot().imService.FetchChatMessages(chatID, cursor, commChatPageSize)
}

func (c *commChatCache) merge(chatID string, messages []model.CommChatMessage) int {
	newFiles := 0
	for _, msg := range messages {
		if msg.ChatID != chatID || msg.MessageID == "" {
			continue
		}
		if msg.Deleted {
			delete(c.messages, msg.MessageID)
			continue
		}
		old := c.messages[msg.MessageID]
		if len(old.Files) == 0 && len(msg.Files) > 0 {
			newFiles++
		}
		c.messages[msg.MessageID] = msg
	}
	return newFiles
}

func (c *commChatCache) mergeHistory(chatID string, page []model.CommChatMessage) int {
	if c.historyIDs == nil {
		c.historyIDs = make(map[string]bool)
	}
	for _, msg := range page {
		if msg.Deleted {
			delete(c.historyIDs, msg.MessageID)
		} else {
			c.historyIDs[msg.MessageID] = true
		}
	}
	return c.merge(chatID, page)
}

func (s *WorkbenchService) syncCommChatHead(c *commChatCache, chatID string, actor []string, refresh bool) error {
	pages := 0
	remainingHistoryPages := c.loadedPages
	var headID string
	var fetched []model.CommChatMessage
	for cursor := ""; ; {
		page, more, next, err := s.fetchCommChatPage(chatID, cursor, actor)
		if err != nil {
			return err
		}
		pages++
		if headID == "" && len(page) != 0 {
			headID = page[0].MessageID
		}
		fetched = append(fetched, page...)
		if refresh || c.lastSync.IsZero() {
			// Retain the already loaded history even if new arrivals push it back.
			if remainingHistoryPages == c.loadedPages && c.headID != "" {
				for _, msg := range page {
					if msg.MessageID == c.headID {
						remainingHistoryPages--
						break
					}
				}
			} else {
				remainingHistoryPages--
			}
			if more && next != "" && next != cursor && remainingHistoryPages > 0 {
				cursor = next
				continue
			}
			// Replace the verified history window only after every requested page
			// succeeds. WebSocket messages may arrive before the history endpoint catches up.
			for id := range c.historyIDs {
				delete(c.messages, id)
			}
			clear(c.historyIDs)
			c.loadedPages = pages
			c.nextCursor, c.hasMore = next, more && next != "" && next != cursor
			break
		}
		// Fill the gap between the refreshed head and the previously synced history.
		overlap := false
		for _, msg := range page {
			if msg.MessageID == c.headID {
				overlap = true
				break
			}
		}
		if overlap {
			c.loadedPages += pages - 1
			break
		}
		if !more || next == "" || next == cursor {
			c.loadedPages = pages
			c.nextCursor, c.hasMore = "", false
			break
		}
		cursor = next
	}
	c.mergeHistory(chatID, fetched)
	if err := s.commAccounts().ReconcileCommUnread(chatID, c.messages); err != nil {
		return err
	}
	c.headID, c.lastSync = headID, time.Now()
	return nil
}

// CommChatMessages returns the currently loaded window. A cursor extends that window;
// replaying a consumed cursor is safe because the messages are keyed by ID.
func (s *WorkbenchService) CommChatMessages(chatID, cursor string, filesOnly, refresh bool, actor ...string) (CommChatPage, error) {
	c := s.commChatBucket(chatID)
	c.Lock()
	locked := true
	defer func() {
		if locked {
			c.Unlock()
		}
	}()
	if c.lastSync.IsZero() || refresh || (cursor == "" && time.Since(c.lastSync) > commChatSyncInterval) {
		if err := s.syncCommChatHead(c, chatID, actor, refresh); err != nil {
			return CommChatPage{}, err
		}
	}
	matching, pages := 0, 0
	if cursor == "" && filesOnly {
		for _, msg := range c.messages {
			if len(msg.Files) > 0 {
				matching++
			}
		}
	}
	if cursor != "" && cursor == c.nextCursor && c.hasMore {
		count, err := s.extendCommChat(c, chatID, actor)
		if err != nil {
			return CommChatPage{}, err
		}
		matching, pages = count, 1
	}
	if filesOnly && (cursor == "" || pages > 0) {
		for pages < commChatExtraPages && matching < commChatFileTarget && c.hasMore {
			count, err := s.extendCommChat(c, chatID, actor)
			if err != nil {
				return CommChatPage{}, err
			}
			matching += count
			pages++
		}
	}
	out := CommChatPage{
		Messages: make([]model.CommChatMessage, 0, len(c.messages)),
		HasMore:  c.hasMore,
	}
	if c.hasMore {
		out.NextCursor = c.nextCursor
	}
	for _, msg := range c.messages {
		if !filesOnly || len(msg.Files) > 0 {
			out.Messages = append(out.Messages, msg)
		}
	}
	c.Unlock()
	locked = false
	sort.Slice(out.Messages, func(i, j int) bool {
		a, b := out.Messages[i], out.Messages[j]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.MessageID > b.MessageID
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	var openID string
	if len(actor) > 0 {
		openID = actor[0]
	}
	s.backfillCommSenders(c, chatID, openID, out.Messages)
	return out, nil
}

func (s *WorkbenchService) extendCommChat(c *commChatCache, chatID string, actor []string) (int, error) {
	page, more, next, err := s.fetchCommChatPage(chatID, c.nextCursor, actor)
	if err != nil {
		return 0, err
	}
	c.hasMore = more && next != "" && next != c.nextCursor
	c.nextCursor = next
	c.loadedPages++
	count := c.mergeHistory(chatID, page)
	return count, s.commAccounts().ReconcileCommUnread(chatID, c.messages)
}

func (s *WorkbenchService) CommChatResource(chatID, msgID, key, typ string, actor ...string) (*MessageResource, error) {
	if !feishu.ValidResourceID(msgID) || !feishu.ValidResourceID(key) || (typ != feishu.ResTypeImage && typ != feishu.ResTypeFile) {
		return nil, ErrResourceBadRequest
	}
	if s.cfg.Snapshot().Server.Mock {
		return mockCommResource(chatID, msgID, key, typ)
	}
	im := s.commChatRoot().imService
	verify, download := im.VerifyMessageInChat, im.DownloadResourceAsBot
	if len(actor) > 0 {
		var err error
		im, err = s.actorIMFor(actor[0])
		if err != nil {
			return nil, err
		}
		verify, download = im.VerifyMessageInChatAsUser, im.DownloadMessageResource
	}
	ok, err := verify(chatID, msgID)
	if err != nil {
		return nil, fmt.Errorf("验证沟通群消息归属失败: %w", err)
	}
	if !ok {
		return nil, ErrResourceNotFound
	}
	data, contentType, err := download(msgID, key, typ)
	if err != nil {
		return nil, err
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	return &MessageResource{Data: data, ContentType: contentType}, nil
}

func mockCommChats() []model.CommChat {
	return []model.CommChat{{ChatID: "oc_mock_comm_1", Name: "客户交付沟通群"}, {ChatID: "oc_mock_comm_2", Name: "内部实施沟通群"}}
}

func mockCommMessages(chatID string) []model.CommChatMessage {
	label := "客户交付"
	if chatID == "oc_mock_comm_2" {
		label = "内部实施"
	}
	now := time.Now().Truncate(24 * time.Hour).Add(2 * time.Hour)
	rows := []struct{ msgType, content string }{
		{"text", "今天已完成" + label + "联调，待确认验收清单。"},
		{"image", "预览效果\n\n![截图](feishu-res://image/%s/mock_preview?name=" + url.QueryEscape("联调预览.png") + ")"},
		{"file", "[交付排期.xlsx](feishu-res://file/%s/mock_schedule?name=" + url.QueryEscape("交付排期.xlsx") + ")"},
		{"file", "[验收说明.docx](feishu-res://file/%s/mock_acceptance?name=" + url.QueryEscape("验收说明.docx") + ")"},
		{"file", "[联调记录.pdf](feishu-res://file/%s/mock_record?name=" + url.QueryEscape("联调记录.pdf") + ")"},
		{"text", "本周进展已更新至[交付纪要](https://demo.feishu.cn/docx/DeliveryNotes)。"},
	}
	out := make([]model.CommChatMessage, 0, len(rows))
	for i, row := range rows {
		id := fmt.Sprintf("om_%s_%d", chatID, i)
		out = append(out, feishu.NewCommChatMessage(chatID, &model.Message{
			FeishuMsgID: id, SenderID: "ou_mock_comm", SenderName: "林晓", SenderType: "user",
			MsgType: row.msgType, Content: replaceMockMsgID(row.content, id), CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		}))
	}
	return out
}

func mockCommResource(chatID, msgID, key, typ string) (*MessageResource, error) {
	for _, msg := range mockCommMessages(chatID) {
		if msg.MessageID != msgID {
			continue
		}
		for _, file := range msg.Files {
			u, err := url.Parse(file.URL)
			if err != nil || file.Kind == "link" || path.Base(u.Path) != key || u.Query().Get("type") != typ {
				continue
			}
			ext := path.Ext(u.Query().Get("name"))
			data := mockCommFiles[key]
			if len(data) == 0 {
				break
			}
			return &MessageResource{Data: data, ContentType: mime.TypeByExtension(ext)}, nil
		}
	}
	return nil, ErrResourceNotFound
}
