package feishu

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"ibpc-workbench/model"
)

func (s *IMService) ListBotChats() ([]ChatInfo, error) {
	chats := make([]ChatInfo, 0)
	for cursor := ""; ; {
		items, next, more, err := fetchChatsPage(cursor, s.client.DoTenantRequest)
		if err != nil {
			return nil, err
		}
		chats = append(chats, items...)
		if !more || next == "" || next == cursor {
			return chats, nil
		}
		cursor = next
	}
}

func (s *IMService) FetchChatMessages(chatID, pageToken string, pageSize int) ([]model.CommChatMessage, bool, string, error) {
	return s.fetchChatMessages(chatID, pageToken, pageSize, s.client.DoTenantRequest)
}

func (s *IMService) FetchChatMessagesAsUser(chatID, pageToken string, pageSize int) ([]model.CommChatMessage, bool, string, error) {
	return s.fetchChatMessages(chatID, pageToken, pageSize, s.client.DoUserRequest)
}

func (s *IMService) fetchChatMessages(chatID, pageToken string, pageSize int, request func(string, string, any) ([]byte, error)) ([]model.CommChatMessage, bool, string, error) {
	q := url.Values{
		"container_id_type": {"chat"}, "container_id": {chatID},
		"sort_type": {"ByCreateTimeDesc"}, "page_size": {strconv.Itoa(pageSize)},
	}
	items, more, next, err := fetchMessagePage(q, pageToken, request)
	if err != nil {
		return nil, false, "", err
	}
	messages := make([]model.CommChatMessage, 0, len(items))
	for _, item := range items {
		if !ValidResourceID(item.MessageID) || (item.ChatID != "" && item.ChatID != chatID) {
			continue
		}
		if item.Deleted {
			messages = append(messages, model.CommChatMessage{MessageID: item.MessageID, ChatID: chatID, Deleted: true})
			continue
		}
		msg := s.parseFeishuMessage(item)
		if item.MsgType == "merge_forward" {
			if details, err := fetchMessageItems(item.MessageID, request); err == nil {
				msg.Content = s.renderMergeForwardItems(item.MessageID, details)
			}
		}
		messages = append(messages, NewCommChatMessage(chatID, msg))
	}
	return messages, more, next, nil
}

var (
	commParagraphStart = regexp.MustCompile("(?i)^<p(?:\\s[^<>]*)?>")
	commParagraphEnd   = regexp.MustCompile("(?i)</p>$")
	commParagraphBreak = regexp.MustCompile("(?i)</p>\\s*<p(?:\\s[^<>]*)?>")
	commLineBreak      = regexp.MustCompile("(?i)<br\\s*/?>")
)

// Feishu text and post normally produce Markdown. Some rich payloads still
// contain paragraph wrappers. Leave other angle-bracket text to Markdown.
func normalizeCommParagraphs(content string) string {
	text := strings.TrimSpace(content)
	if !commParagraphStart.MatchString(text) || !commParagraphEnd.MatchString(text) {
		return content
	}
	text = commParagraphStart.ReplaceAllString(text, "")
	text = commParagraphEnd.ReplaceAllString(text, "")
	text = commParagraphBreak.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(commLineBreak.ReplaceAllString(text, "\n"))
}

func NewCommChatMessage(chatID string, msg *model.Message) model.CommChatMessage {
	proxy := func(typ, id, key, name string) string {
		// All resources, including merged forwards, are served under the containing message.
		if id != msg.FeishuMsgID {
			return "#"
		}
		q := url.Values{"type": {typ}}
		if name != "" {
			q.Set("name", name)
		}
		return "/api/comm-chats/" + url.PathEscape(chatID) + "/messages/" + url.PathEscape(id) + "/resources/" + url.PathEscape(key) + "?" + q.Encode()
	}
	message := model.CommChatMessage{
		MessageID: msg.FeishuMsgID, ChatID: chatID, SenderID: msg.SenderID, SenderName: msg.SenderName,
		SenderAvatar: msg.SenderAvatar, SenderType: msg.SenderType, MsgType: msg.MsgType,
		ReplyTo: msg.ReplyTo, Content: RewriteResourceRefs(normalizeCommParagraphs(msg.Content), proxy), CreatedAt: msg.CreatedAt, Files: make([]model.CommChatFile, 0),
	}
	for _, f := range ExtractMessageFiles(msg.Content) {
		target := f.URL
		if f.Kind == ConvFileLink {
			u, err := url.Parse(f.URL)
			if err != nil {
				continue
			}
			host := u.Hostname()
			if host != "feishu.cn" && host != "larkoffice.com" && !strings.HasSuffix(host, ".feishu.cn") && !strings.HasSuffix(host, ".larkoffice.com") {
				continue
			}
			if f.Name == "" {
				f.Name = f.URL
			}
		} else {
			if f.ResMsgID != msg.FeishuMsgID {
				continue
			}
			target = RewriteResourceRefs(f.URL, proxy)
		}
		message.Files = append(message.Files, model.CommChatFile{Kind: f.Kind, Type: f.Type, Name: f.Name, URL: target})
	}
	return message
}

const messageWithdrawnCode = 230011

// VerifyMessageInChat requires a live, top-level message with a matching chat ID.
func (s *IMService) VerifyMessageInChat(chatID, messageID string) (bool, error) {
	return s.verifyMessageInChat(chatID, messageID, s.client.DoTenantRequest)
}

func (s *IMService) VerifyMessageInChatAsUser(chatID, messageID string) (bool, error) {
	return s.verifyMessageInChat(chatID, messageID, s.client.DoUserRequest)
}

func (s *IMService) verifyMessageInChat(chatID, messageID string, request func(string, string, any) ([]byte, error)) (bool, error) {
	if chatID == "" || !ValidResourceID(messageID) {
		return false, nil
	}
	items, err := fetchMessageItems(messageID, request)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) && (apiErr.HTTPStatus == 404 || apiErr.Code == messageWithdrawnCode) {
			return false, nil
		}
		return false, err
	}
	for _, msg := range items {
		if msg.MessageID == messageID && msg.ChatID == chatID && !msg.Deleted && msg.UpperMessageID == "" {
			return true, nil
		}
	}
	return false, nil
}

func (s *IMService) DownloadResourceAsBot(messageID, key, typ string) ([]byte, string, error) {
	path, err := messageResourcePath(messageID, key, typ)
	if err != nil {
		return nil, "", err
	}
	return s.client.DoTenantRequestRaw("GET", path, MaxResourceBytes)
}

func messageResourcePath(messageID, key, typ string) (string, error) {
	if !ValidResourceID(messageID) || !ValidResourceID(key) || (typ != ResTypeImage && typ != ResTypeFile) {
		return "", fmt.Errorf("非法的消息资源参数")
	}
	return fmt.Sprintf("/open-apis/im/v1/messages/%s/resources/%s?type=%s", url.PathEscape(messageID), url.PathEscape(key), typ), nil
}

// renderCardDocumentButton renders the document target without executing a card action.
func renderCardDocumentButton(el map[string]any) string {
	targets := []any{el["url"], el["multi_url"]}
	behaviors, _ := el["behaviors"].([]any)
	for _, item := range behaviors {
		if action, ok := item.(map[string]any); ok && action["type"] == "open_url" {
			targets = append(targets, action)
		}
	}
	var links []string
	seen := make(map[string]bool)
	for _, target := range targets {
		switch target := target.(type) {
		case string:
			links = append(links, target)
		case map[string]any:
			for _, key := range []string{"url", "default_url", "pc_url", "ios_url", "android_url"} {
				if value, ok := target[key].(string); ok {
					links = append(links, value)
				}
			}
		}
	}
	name := escapeLinkText(textOrString(el["text"]))
	var out []string
	for _, raw := range links {
		target, _, ok := NormalizeFeishuDocURL(raw)
		if !ok || seen[target] {
			continue
		}
		seen[target] = true
		label := name
		if label == "" {
			label = target
		}
		out = append(out, "["+label+"]("+target+")")
	}
	return strings.Join(out, " ")
}
