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
	messages   map[string]model.CommChatMessage
	headID     string
	nextCursor string
	hasMore    bool
	lastSync   time.Time
}

type CommChatPage struct {
	Messages   []model.CommChatMessage `json:"messages"`
	NextCursor string                  `json:"next_cursor"`
	HasMore    bool                    `json:"has_more"`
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

// RequireCommChat 先核实当前账号的群成员身份（管理员也不豁免），再确认该群在本人这个项目的清单里。
// 呆呆鸟协同群直接拒绝，并且不会为了拒绝它去拉消息。
func (s *WorkbenchService) RequireCommChat(projectID, openID, chatID string, check func(string, string) error) error {
	if strings.TrimSpace(chatID) == "" || s.isCollaborationChat(chatID) {
		return ErrCommChatNotFound
	}
	if check == nil {
		check = s.RequireChatMember
	}
	if err := check(openID, chatID); err != nil {
		return err
	}
	if !s.commAccounts().HasCommPin(projectID, openID, chatID) {
		return ErrCommChatNotFound
	}
	return nil
}

// ListCommChats 只返回这个人在当前项目里选过的群，顺序不变。不在群里的仍留在清单中，但未读记为 0。
func (s *WorkbenchService) ListCommChats(projectID, openID string, check func(string, string) error) ([]model.CommChatView, error) {
	pins := s.commAccounts().GetCommPins(projectID, openID)
	out := make([]model.CommChatView, 0, len(pins))
	for _, pin := range pins {
		inChat, err := s.commMembership(openID, pin.ChatID, check)
		if err != nil {
			return nil, err
		}
		unread := pin.Unread
		if !inChat || unread < 0 {
			unread = 0
		}
		out = append(out, model.CommChatView{ChatID: pin.ChatID, Name: pin.Name, InChat: inChat, Unread: unread})
	}
	return out, nil
}

func (s *WorkbenchService) fetchCommChatPage(chatID, cursor string) ([]model.CommChatMessage, bool, string, error) {
	if s.cfg.Snapshot().Server.Mock {
		if cursor != "" {
			return nil, false, "", nil
		}
		return mockCommMessages(chatID), false, "", nil
	}
	return s.commChatRoot().imService.FetchChatMessages(chatID, cursor, commChatPageSize)
}

func (c *commChatCache) merge(chatID string, messages []model.CommChatMessage) int {
	newFiles := 0
	for _, msg := range messages {
		if msg.ChatID != chatID || msg.MessageID == "" {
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

func (s *WorkbenchService) syncCommChatHead(c *commChatCache, chatID string) error {
	var headID string
	var fetched []model.CommChatMessage
	for cursor := ""; ; {
		page, more, next, err := s.fetchCommChatPage(chatID, cursor)
		if err != nil {
			return err
		}
		if headID == "" && len(page) != 0 {
			headID = page[0].MessageID
		}
		fetched = append(fetched, page...)
		if c.lastSync.IsZero() {
			c.nextCursor, c.hasMore = next, more && next != ""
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
			break
		}
		if !more || next == "" || next == cursor {
			c.nextCursor, c.hasMore = "", false
			break
		}
		cursor = next
	}
	c.merge(chatID, fetched)
	c.headID, c.lastSync = headID, time.Now()
	return nil
}

// CommChatMessages returns the currently loaded window. A cursor extends that window;
// replaying a consumed cursor is safe because the messages are keyed by ID.
func (s *WorkbenchService) CommChatMessages(chatID, cursor string, filesOnly, refresh bool) (CommChatPage, error) {
	c := s.commChatBucket(chatID)
	c.Lock()
	defer c.Unlock()
	if c.lastSync.IsZero() || refresh || (cursor == "" && time.Since(c.lastSync) > commChatSyncInterval) {
		if err := s.syncCommChatHead(c, chatID); err != nil {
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
		count, err := s.extendCommChat(c, chatID)
		if err != nil {
			return CommChatPage{}, err
		}
		matching, pages = count, 1
	}
	if filesOnly && (cursor == "" || pages > 0) {
		for pages < commChatExtraPages && matching < commChatFileTarget && c.hasMore {
			count, err := s.extendCommChat(c, chatID)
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
	sort.Slice(out.Messages, func(i, j int) bool {
		a, b := out.Messages[i], out.Messages[j]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.MessageID > b.MessageID
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	return out, nil
}

func (s *WorkbenchService) extendCommChat(c *commChatCache, chatID string) (int, error) {
	page, more, next, err := s.fetchCommChatPage(chatID, c.nextCursor)
	if err != nil {
		return 0, err
	}
	c.hasMore = more && next != "" && next != c.nextCursor
	c.nextCursor = next
	return c.merge(chatID, page), nil
}

func (s *WorkbenchService) CommChatResource(chatID, msgID, key, typ string) (*MessageResource, error) {
	if !feishu.ValidResourceID(msgID) || !feishu.ValidResourceID(key) || (typ != feishu.ResTypeImage && typ != feishu.ResTypeFile) {
		return nil, ErrResourceBadRequest
	}
	if s.cfg.Snapshot().Server.Mock {
		return mockCommResource(chatID, msgID, key, typ)
	}
	im := s.commChatRoot().imService
	ok, err := im.VerifyMessageInChat(chatID, msgID)
	if err != nil {
		return nil, fmt.Errorf("验证沟通群消息归属失败: %w", err)
	}
	if !ok {
		return nil, ErrResourceNotFound
	}
	data, contentType, err := im.DownloadResourceAsBot(msgID, key, typ)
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
