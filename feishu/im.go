package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

type IMService struct {
	client     *Client
	cfg        *config.AppConfig
	userLookup func(idOrName string) (name, avatar string)

	// chatMu 保护按群名称解析出的群 ID 缓存（不回写 cfg，避免无锁写配置）
	chatMu         sync.Mutex
	resolvedChatID string

	// mergeFwdCache 合并转发消息渲染结果缓存（message_id → Markdown；合并转发内容不可变，避免每次轮询重复拉取）
	mergeFwdCache *sync.Map
}

const (
	// topicLookbackDays 拉取群话题的时间窗口（天）
	topicLookbackDays = 14
	// maxMessagePages 冷缓存补齐历史时的最大翻页数
	maxMessagePages = 10
	// threadIncrementalPageSize 飞书「获取会话历史消息」单页上限。增量同步每次只拉一页。
	threadIncrementalPageSize = 50
	// threadIncrementalMaxPages 增量倒序回翻的页数上限（每页 50 条）
	threadIncrementalMaxPages = 10
)

func NewIMService(client *Client, cfg *config.AppConfig) *IMService {
	return &IMService{
		client:        client,
		mergeFwdCache: &sync.Map{},
		cfg:           cfg,
	}
}

// WithClient 为独立的飞书身份创建 IM 服务，复用人员反查与不可变的合并转发缓存。
func (s *IMService) WithClient(client *Client) *IMService {
	return &IMService{client: client, cfg: s.cfg, userLookup: s.userLookup, mergeFwdCache: s.mergeFwdCache}
}

// SetUserLookup 设置人员姓名与飞书头像反查回调
func (s *IMService) SetUserLookup(lookup func(idOrName string) (string, string)) {
	s.userLookup = lookup
}

type sendMsgResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		MessageID  string `json:"message_id"`
		RootID     string `json:"root_id"`
		ThreadID   string `json:"thread_id"`
		ChatID     string `json:"chat_id"`
		CreateTime string `json:"create_time"`
	} `json:"data"`
}

// FeishuTopic 飞书群话题实体
type FeishuTopic struct {
	MessageID    string
	ThreadID     string
	Title        string
	Content      string
	SenderID     string
	SenderName   string
	SenderAvatar string
	CreateTime   time.Time
}

// ResolveChatID 自动根据群名称或已配置的 chat_id 动态定位目标协同群（找不到时返回错误，不回退到硬编码群）
func (s *IMService) ResolveChatID() (string, error) {
	snapshot := s.cfg.Snapshot()
	// 1. 如果配置了具体的群 ID，优先直接使用
	if id := strings.TrimSpace(snapshot.Feishu.GroupChatID); id != "" {
		return id, nil
	}

	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.resolvedChatID != "" {
		return s.resolvedChatID, nil
	}

	targetName := strings.TrimSpace(snapshot.Feishu.GroupName)
	if targetName == "" {
		targetName = "【百胜iBPC实施项目】呆呆鸟"
	}

	// 2. 分页从用户/机器人所在群列表中检索匹配（精确匹配优先，其次包含匹配）
	fuzzyID := ""
	pageToken := ""
	for page := 0; page < 50; page++ {
		q := url.Values{}
		q.Set("page_size", "100")
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		respBytes, err := s.client.DoUserRequest("GET", "/open-apis/im/v1/chats?"+q.Encode(), nil)
		if err != nil {
			return "", fmt.Errorf("查询飞书群列表失败: %w", err)
		}
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				HasMore   bool   `json:"has_more"`
				PageToken string `json:"page_token"`
				Items     []struct {
					ChatID string `json:"chat_id"`
					Name   string `json:"name"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			return "", fmt.Errorf("解析飞书群列表失败: %w", err)
		}
		if resp.Code != 0 {
			return "", fmt.Errorf("查询飞书群列表接口错误 [code=%d]: %s", resp.Code, resp.Msg)
		}
		for _, item := range resp.Data.Items {
			if item.Name == targetName {
				s.resolvedChatID = item.ChatID
				return item.ChatID, nil
			}
			if fuzzyID == "" && strings.Contains(item.Name, targetName) {
				fuzzyID = item.ChatID
			}
		}
		if !resp.Data.HasMore || resp.Data.PageToken == "" {
			break
		}
		pageToken = resp.Data.PageToken
	}
	if fuzzyID != "" {
		s.resolvedChatID = fuzzyID
		return fuzzyID, nil
	}

	return "", fmt.Errorf("未找到名称为「%s」的飞书群（当前身份：%s）。请确认当前身份已在该群中，或在配置中填写 group_chat_id", targetName, s.client.currentIdentity())
}

// IsInChat checks whether the CURRENT user token's owner belongs to the group.
// When the user OAuth token lacks im:chat:readonly for /members/is_in_chat (code 99991679),
// it falls back to scanning the user's own /open-apis/im/v1/chats list (authorized by im:chat:read).
// tenant_access_token would check the bot instead and must never be used here.
func (s *IMService) IsInChat(chatID string) (bool, error) {
	member, err := s.IsInChatAsUser(chatID)
	if IsMissingScopeError(err) {
		return s.isInChatViaChatList(chatID)
	}
	return member, err
}

// IsInChatAsUser checks a single chat without downloading the user's group list.
func (s *IMService) IsInChatAsUser(chatID string) (bool, error) {
	if !ValidLinkToken(chatID) {
		return false, fmt.Errorf("飞书群 ID 无效")
	}
	path := "/open-apis/im/v1/chats/" + url.PathEscape(chatID) + "/members/is_in_chat"
	b, err := s.client.DoUserRequest("GET", path, nil)
	if err != nil {
		return false, err
	}
	data, err := parseEnvelope(b, "确认本人是否在飞书群")
	if err != nil {
		return false, err
	}
	var d struct {
		IsInChat *bool `json:"is_in_chat"`
	}
	if err := json.Unmarshal(data, &d); err != nil || d.IsInChat == nil {
		return false, fmt.Errorf("飞书群成员验证返回值缺失")
	}
	return *d.IsInChat, nil
}

// ChatInfo 飞书群（项目关联协同群时供选择）
type ChatInfo struct {
	ChatID   string `json:"chat_id"`
	Name     string `json:"name"`
	ChatMode string `json:"chat_mode,omitempty"`
	ChatType string `json:"chat_type,omitempty"`
}

// ChatMember 飞书群成员（用于人员字段搜索候选人）
type ChatMember struct {
	OpenID string `json:"open_id"`
	Name   string `json:"name"`
}

// ListChatMembers 获取指定飞书群内的成员 open_id 与姓名（最多 10 页，使用应用令牌）。
func (s *IMService) ListChatMembers(chatID string) ([]ChatMember, error) {
	return s.listChatMembers(chatID, 10, s.client.DoRequest)
}

func (s *IMService) ListChatMembersAsTenant(chatID string) ([]ChatMember, error) {
	return s.listChatMembers(chatID, 10, s.client.DoTenantRequest)
}

func (s *IMService) ListChatMembersAsUser(chatID string) ([]ChatMember, error) {
	return s.listChatMembers(chatID, 10, s.client.DoUserRequest)
}

func (s *IMService) listChatMembers(chatID string, maxPages int, request func(string, string, any) ([]byte, error)) ([]ChatMember, error) {
	if !ValidLinkToken(chatID) {
		return nil, fmt.Errorf("飞书群 ID 无效")
	}
	out := make([]ChatMember, 0)
	pageToken := ""
	for page := 0; page < maxPages; page++ {
		path := "/open-apis/im/v1/chats/" + url.PathEscape(chatID) + "/members?member_id_type=open_id&page_size=100"
		if pageToken != "" {
			path += "&page_token=" + url.QueryEscape(pageToken)
		}
		respBytes, err := request("GET", path, nil)
		if err != nil {
			return nil, fmt.Errorf("查询飞书群成员失败: %w", err)
		}
		data, err := parseEnvelope(respBytes, "查询飞书群成员")
		if err != nil {
			return nil, err
		}
		var pageData struct {
			HasMore   bool   `json:"has_more"`
			PageToken string `json:"page_token"`
			Items     []struct {
				MemberIDType string `json:"member_id_type"`
				MemberID     string `json:"member_id"`
				Name         string `json:"name"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &pageData); err != nil {
			return nil, fmt.Errorf("解析飞书群成员失败: %w", err)
		}
		for _, item := range pageData.Items {
			id := strings.TrimSpace(item.MemberID)
			if id == "" {
				continue
			}
			if item.MemberIDType != "" && item.MemberIDType != "open_id" {
				continue
			}
			out = append(out, ChatMember{
				OpenID: id,
				Name:   strings.TrimSpace(item.Name),
			})
		}
		if !pageData.HasMore || pageData.PageToken == "" || pageData.PageToken == pageToken {
			break
		}
		pageToken = pageData.PageToken
	}
	return out, nil
}

func (s *IMService) fetchChatsPage(pageToken string) ([]ChatInfo, string, bool, error) {
	return fetchChatsPage(pageToken, s.client.DoUserRequest)
}

func fetchChatsPage(pageToken string, request func(string, string, any) ([]byte, error)) ([]ChatInfo, string, bool, error) {
	q := url.Values{}
	q.Set("page_size", "100")
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	respBytes, err := request("GET", "/open-apis/im/v1/chats?"+q.Encode(), nil)
	if err != nil {
		return nil, "", false, fmt.Errorf("查询飞书群列表失败: %w", err)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			HasMore   bool       `json:"has_more"`
			PageToken string     `json:"page_token"`
			Items     []ChatInfo `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, "", false, fmt.Errorf("解析飞书群列表失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, "", false, fmt.Errorf("查询飞书群列表接口错误 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return resp.Data.Items, resp.Data.PageToken, resp.Data.HasMore, nil
}

func (s *IMService) isInChatViaChatList(chatID string) (bool, error) {
	pageToken := ""
	for page := 0; page < 20; page++ {
		items, nextToken, hasMore, err := s.fetchChatsPage(pageToken)
		if err != nil {
			return false, err
		}
		for _, item := range items {
			if item.ChatID == chatID {
				return true, nil
			}
		}
		if !hasMore || nextToken == "" {
			return false, nil
		}
		pageToken = nextToken
	}
	return false, fmt.Errorf("用户飞书群超过 2000 个，无法完成群成员列表兜底核验")
}

// SearchUserChats returns a single page using the current user's identity.
func (s *IMService) SearchUserChats(query string) ([]ChatInfo, error) {
	path := "/open-apis/im/v1/chats"
	q := url.Values{"page_size": {"50"}}
	if query = strings.TrimSpace(query); query != "" {
		path += "/search"
		q.Set("query", query)
	}
	raw, err := s.client.DoUserRequest("GET", path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	data, err := parseEnvelope(raw, "搜索飞书群")
	if err != nil {
		return nil, err
	}
	var page struct {
		Items []ChatInfo `json:"items"`
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, err
	}
	return page.Items, nil
}

// ListChats 当前身份（请求已装载登录人的个人令牌）所在的飞书群，最多翻 20 页。
func (s *IMService) ListChats() ([]ChatInfo, error) {
	out := make([]ChatInfo, 0)
	pageToken := ""
	for page := 0; page < 20; page++ {
		items, nextToken, hasMore, err := s.fetchChatsPage(pageToken)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if !hasMore || nextToken == "" {
			break
		}
		pageToken = nextToken
	}
	return out, nil
}

// DispatchTaskTopic 以开发者本人身份在 iBPC 呆呆鸟协同群发起一个话题帖子（task 可为 nil，表示通用协同）。
// 正文采用第一人称自然表达，不带第三人称发起人姓名及结构化表单外壳；开发连接信息只以文档 ID（纯文本）形式出现，
// 不出现链接与任何连接凭据/IP/密码，也不使用敏感措辞。成功后返回 message_id 和 thread_id。
func (s *IMService) DispatchTaskTopic(task *model.Task, convTitle, initialPrompt string, secureDoc *SecureDocResult, _ string, repoNames ...string) (messageID, threadID string, err error) {
	chatID, err := s.ResolveChatID()
	if err != nil {
		return "", "", err
	}

	convTitle = strings.TrimSpace(convTitle)
	if convTitle == "" {
		convTitle = "方案评审"
	}
	titleRunes := []rune(convTitle)
	if len(titleRunes) > 80 {
		convTitle = string(titleRunes[:80])
	}

	var postTitle string
	if task != nil && !task.CodeHidden && strings.TrimSpace(task.Code) != "" {
		code := strings.TrimSpace(task.Code)
		if strings.HasPrefix(convTitle, code) {
			postTitle = convTitle
		} else {
			postTitle = fmt.Sprintf("%s %s", code, convTitle)
		}
	} else {
		postTitle = convTitle
	}
	if runes := []rune(postTitle); len(runes) > topicTitleMaxRunes {
		postTitle = string(runes[:topicTitleMaxRunes])
	}

	contentParagraphs := buildTopicParagraphs(task, convTitle, initialPrompt, secureDoc, "", repoNames...)

	postBody := map[string]interface{}{
		"zh_cn": map[string]interface{}{
			"title":   postTitle,
			"content": contentParagraphs,
		},
	}
	postBodyBytes, _ := json.Marshal(postBody)

	reqPayload := map[string]interface{}{
		"receive_id": chatID,
		"msg_type":   "post",
		"content":    string(postBodyBytes),
	}

	respBytes, err := s.client.DoUserRequest("POST", "/open-apis/im/v1/messages?receive_id_type=chat_id", reqPayload)
	if err != nil {
		return "", "", fmt.Errorf("向飞书群发起开发任务话题失败: %w", err)
	}

	var resp sendMsgResp
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return "", "", fmt.Errorf("解析发消息响应失败: %w, 原始返回: %s", err, truncateForLog(string(respBytes), 300))
	}

	if resp.Code != 0 {
		return "", "", fmt.Errorf("飞书发消息失败 [code=%d]: %s", resp.Code, resp.Msg)
	}

	tID := resp.Data.ThreadID
	if tID == "" {
		tID = resp.Data.MessageID
	}

	return resp.Data.MessageID, tID, nil
}

// buildTopicParagraphs 构建自然对话口吻的话题首条富文本（post）段落。
// 不拼接结构化表单、不写第三人称发起人姓名，只保留用户正文（或自然兜底句）、可选 FS 文档引用与纯文本连接文档 ID。
func buildTopicParagraphs(task *model.Task, convTitle, initialPrompt string, secureDoc *SecureDocResult, _ string, repoNames ...string) [][]map[string]interface{} {
	var paragraphs [][]map[string]interface{}
	text := func(t string) map[string]interface{} {
		return map[string]interface{}{"tag": "text", "text": t}
	}

	prompt := strings.TrimSpace(initialPrompt)
	if prompt == "" {
		if task != nil {
			name := strings.TrimSpace(task.Title)
			if name == "" {
				name = strings.TrimSpace(convTitle)
			}
			recID := strings.TrimSpace(task.BitableRecordID)
			if recID == "" {
				recID = strings.TrimSpace(task.ID)
			}
			if recID != "" {
				prompt = fmt.Sprintf("请帮我推进「%s」（条目 ID：%s）。", name, recID)
			} else if name != "" {
				prompt = fmt.Sprintf("请帮我推进「%s」。", name)
			} else {
				prompt = "请帮我一起处理一下这个任务。"
			}
		} else if t := strings.TrimSpace(convTitle); t != "" {
			prompt = fmt.Sprintf("请帮我一起看下「%s」。", t)
		} else {
			prompt = "请帮我一起看下这个问题。"
		}
	}
	paragraphs = append(paragraphs, []map[string]interface{}{text(prompt)})

	if task != nil && strings.TrimSpace(task.FSDocURL) != "" && !strings.Contains(prompt, strings.TrimSpace(task.FSDocURL)) {
		docName := strings.TrimSpace(task.FSDocName)
		if docName == "" {
			docName = "功能设计文档"
		}
		paragraphs = append(paragraphs, []map[string]interface{}{
			text("参考功能文档："),
			{"tag": "a", "href": strings.TrimSpace(task.FSDocURL), "text": docName},
		})
	}

	// 只发文档 ID（纯文本），绝不发文档链接，也避免在群消息正文出现敏感词：
	// 飞书会把消息里的云文档链接识别成可点击的文档卡片，并展开内容预览导致权限失控。
	if secureDoc != nil && strings.TrimSpace(secureDoc.DocToken) != "" {
		var names []string
		for _, n := range repoNames {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		docID := strings.TrimSpace(secureDoc.DocToken)
		var line string
		if len(names) > 0 {
			line = fmt.Sprintf("涉及仓库：%s，开发连接信息见文档：%s", strings.Join(names, "、"), docID)
		} else {
			line = fmt.Sprintf("开发连接信息见文档：%s", docID)
		}
		paragraphs = append(paragraphs, []map[string]interface{}{text(line)})
	}

	return paragraphs
}

// SendThreadReply 以开发者本人身份在指定话题下回复纯文本（不再 @呆呆鸟）
func (s *IMService) SendThreadReply(rootMessageID, text string) (string, error) {
	if rootMessageID == "" {
		return "", fmt.Errorf("root_message_id 不能为空")
	}

	tb, _ := json.Marshal(map[string]string{"text": text})
	contentObj := map[string]interface{}{
		"msg_type": "text",
		"content":  string(tb),
		// 以话题形式回复，保证回复落在话题内
		"reply_in_thread": true,
	}

	path := fmt.Sprintf("/open-apis/im/v1/messages/%s/reply", url.PathEscape(rootMessageID))
	respBytes, err := s.client.DoUserRequest("POST", path, contentObj)
	if err != nil {
		return "", fmt.Errorf("在话题中回复消息失败: %w", err)
	}

	var resp sendMsgResp
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return "", fmt.Errorf("解析回复响应失败: %w, 原始返回: %s", err, truncateForLog(string(respBytes), 300))
	}

	if resp.Code != 0 {
		return "", fmt.Errorf("回复飞书话题失败 [code=%d]: %s", resp.Code, resp.Msg)
	}

	return resp.Data.MessageID, nil
}

// FetchGroupTopics 从飞书群拉取最新的话题帖子列表
func (s *IMService) FetchGroupTopics(chatID string) ([]*FeishuTopic, error) {
	snapshot := s.cfg.Snapshot()
	if chatID == "" {
		var err error
		chatID, err = s.ResolveChatID()
		if err != nil {
			return nil, err
		}
	}

	q := url.Values{}
	q.Set("container_id_type", "chat")
	q.Set("container_id", chatID)
	q.Set("sort_type", "ByCreateTimeDesc")
	q.Set("page_size", "50")
	q.Set("start_time", strconv.FormatInt(time.Now().AddDate(0, 0, -topicLookbackDays).Unix(), 10))

	items, err := s.listMessages(q, maxMessagePages)
	if err != nil {
		return nil, fmt.Errorf("拉取群话题失败: %w", err)
	}

	var topics []*FeishuTopic
	for _, it := range items {
		if it.MsgType == "system" {
			continue
		}
		if isThreadReply(it) {
			continue
		}
		if it.ThreadID == "" {
			it.ThreadID = it.MessageID
		}

		title, content := extractTopicTitleAndContent(it)
		if title == "" {
			continue
		}

		ms, _ := strconv.ParseInt(it.CreateTime, 10, 64)
		t := time.UnixMilli(ms)

		senderName := ""
		senderAvatar := ""
		if s.userLookup != nil && it.Sender.ID != "" {
			senderName, senderAvatar = s.userLookup(it.Sender.ID)
		}
		if senderName == "" {
			if it.Sender.ID != "" && it.Sender.ID == snapshot.Feishu.MyUserID && snapshot.Feishu.MyUserName != "" {
				senderName = snapshot.Feishu.MyUserName
				if s.userLookup != nil {
					_, senderAvatar = s.userLookup(senderName)
				}
			} else if it.Sender.SenderType == "app" || strings.Contains(it.Sender.ID, "cli_") {
				senderName = snapshot.Feishu.BotName
				if senderName == "" {
					senderName = "呆呆鸟"
				}
				senderAvatar = "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp"
			}
		}

		topics = append(topics, &FeishuTopic{
			MessageID:    it.MessageID,
			ThreadID:     it.ThreadID,
			Title:        title,
			Content:      content,
			SenderID:     it.Sender.ID,
			SenderName:   senderName,
			SenderAvatar: senderAvatar,
			CreateTime:   t,
		})
	}
	return topics, nil
}

// topicTitleMaxRunes 群话题标题入库上限（按字符计）。只用于防止异常长的首行撑大存储；
// 列表里显示多长由前端按侧栏宽度决定（最多两行，悬停看全文），不能在这里按 20 字硬截断，
// 否则「【DEV-003】」这类编号前缀会把真正的标题挤得只剩十来个字。
const topicTitleMaxRunes = 80

// clipTopicTitle 去掉首尾空白，超过 topicTitleMaxRunes 时截断并加「…」
func clipTopicTitle(s string) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > topicTitleMaxRunes {
		return string(runes[:topicTitleMaxRunes]) + "…"
	}
	return s
}

func extractTopicTitleAndContent(it rawFeishuMessage) (string, string) {
	if it.MsgType == "post" {
		title, full := parsePostContent(it.Body.Content)
		if title != "" {
			return clipTopicTitle(title), full
		}
		// 话题标题只取首行纯文字（去掉加粗/链接/图片等 Markdown 标记）
		firstLine := plainTextLine(strings.Split(full, "\n")[0])
		return clipTopicTitle(firstLine), full
	} else if it.MsgType == "text" {
		var t struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(it.Body.Content), &t) == nil {
			firstLine := strings.Split(strings.TrimSpace(t.Text), "\n")[0]
			firstLine = strings.TrimSpace(firstLine)
			return clipTopicTitle(firstLine), t.Text
		}
	} else if it.MsgType == "file" {
		var f struct {
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(it.Body.Content), &f) == nil && f.FileName != "" {
			return clipTopicTitle("文件: " + f.FileName), f.FileName
		}
	}
	return "", ""
}

// isThreadReply 是否为话题内的回复消息（而非话题根消息）
func isThreadReply(it rawFeishuMessage) bool {
	if it.ParentID != "" {
		return true
	}
	return it.RootID != "" && it.RootID != it.MessageID
}

var ErrThreadDeleted = errors.New("飞书话题已被删除")

func threadHistoryError(err error) error {
	var response *apiError
	if errors.As(err, &response) && (response.HTTPStatus == http.StatusNotFound || response.Code == 230110 || response.Code == 99992354) {
		return fmt.Errorf("%w: %v", ErrThreadDeleted, err)
	}
	return err
}

// listMessages 按 has_more/page_token 翻页拉取消息列表（最多 maxPages 页）
func (s *IMService) listMessages(q url.Values, maxPages int) ([]rawFeishuMessage, error) {
	var all []rawFeishuMessage
	pageToken := ""
	for page := 0; page < maxPages; page++ {
		items, hasMore, next, err := s.fetchMessagePage(q, pageToken)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if !hasMore || next == "" {
			break
		}
		pageToken = next
	}
	return all, nil
}

// fetchMessagePage 请求「获取会话历史消息」的一页
func (s *IMService) fetchMessagePage(q url.Values, pageToken string) ([]rawFeishuMessage, bool, string, error) {
	return fetchMessagePage(q, pageToken, s.client.DoUserRequest)
}

func fetchMessagePage(q url.Values, pageToken string, request func(string, string, any) ([]byte, error)) ([]rawFeishuMessage, bool, string, error) {
	// 默认返回的卡片 content 是「请升级至最新版本客户端」降级内容，必须显式要求完整卡片 JSON
	q.Set(cardMsgContentTypeKey, cardMsgContentTypeVal)
	if pageToken != "" {
		q.Set("page_token", pageToken)
	} else {
		q.Del("page_token")
	}
	respBytes, err := request("GET", "/open-apis/im/v1/messages?"+q.Encode(), nil)
	if err != nil {
		return nil, false, "", err
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			HasMore   bool               `json:"has_more"`
			PageToken string             `json:"page_token"`
			Items     []rawFeishuMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, false, "", fmt.Errorf("解析消息列表失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, false, "", &apiError{Code: resp.Code, Msg: resp.Msg}
	}
	return resp.Data.Items, resp.Data.HasMore, resp.Data.PageToken, nil
}

// FetchMessageByIDAsBot 使用应用身份拉取单条消息的最新状态。
func (s *IMService) FetchMessageByIDAsBot(messageID string) (*model.Message, error) {
	if messageID == "" {
		return nil, nil
	}
	items, err := fetchMessageItems(messageID, s.client.DoTenantRequest)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return s.parseFeishuMessage(items[0]), nil
}

// FetchMessageByID 使用用户身份拉取单条消息的最新状态。
func (s *IMService) FetchMessageByID(messageID string) (*model.Message, error) {
	raw, err := s.fetchRawMessage(messageID)
	if err != nil || raw == nil {
		return nil, err
	}
	return s.parseFeishuMessage(*raw), nil
}

// fetchRawMessage 拉取单条消息。消息不存在时返回 (nil, nil)。
func (s *IMService) fetchRawMessage(messageID string) (*rawFeishuMessage, error) {
	if messageID == "" {
		return nil, nil
	}
	items, err := fetchMessageItems(messageID, s.client.DoUserRequest)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

func fetchMessageItems(messageID string, request func(string, string, any) ([]byte, error)) ([]rawFeishuMessage, error) {
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s?%s=%s", url.PathEscape(messageID), cardMsgContentTypeKey, cardMsgContentTypeVal)
	respBytes, err := request("GET", path, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []rawFeishuMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("解析消息失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, &apiError{Code: resp.Code, Msg: resp.Msg}
	}
	return resp.Data.Items, nil
}

// FetchThreadMessages 拉取指定话题下的消息列表（根消息 + 最近的回复），失败时返回错误。
// 仅用于本地还没有飞书消息游标的冷缓存；已有缓存时用 FetchThreadIncremental。
func (s *IMService) FetchThreadMessages(threadID, rootMessageID string) ([]*model.Message, error) {
	return s.fetchThreadHistory(context.Background(), threadID, rootMessageID, maxMessagePages)
}

// FetchFullThreadHistory follows all pages for a user-requested summary.
func (s *IMService) FetchFullThreadHistory(ctx context.Context, threadID, rootMessageID string) ([]*model.Message, error) {
	return s.fetchThreadHistory(ctx, threadID, rootMessageID, 0)
}

func (s *IMService) fetchThreadHistory(ctx context.Context, threadID, rootMessageID string, maxPages int) ([]*model.Message, error) {
	if rootMessageID == "" && threadID == "" {
		return nil, nil
	}

	var messages []*model.Message
	seenMsgIDs := make(map[string]bool)

	// 1. 如果有 rootMessageID，拉取根消息帖子
	if rootMessageID != "" {
		rootRaw, err := s.fetchRawMessage(rootMessageID)
		if err != nil {
			return nil, fmt.Errorf("拉取话题根消息失败: %w", threadHistoryError(err))
		}
		if rootRaw != nil && rootRaw.Deleted {
			return nil, ErrThreadDeleted
		}
		if rootRaw != nil {
			if threadID == "" && rootRaw.ThreadID != "" {
				threadID = rootRaw.ThreadID
			}
			msg := s.parseFeishuMessage(*rootRaw)
			messages = append(messages, msg)
			seenMsgIDs[msg.ID] = true
		}
	}

	// 2. 如果有 threadID，翻页拉取该话题下的所有互动回复
	if threadID != "" {
		q := url.Values{}
		q.Set("container_id_type", "thread")
		q.Set("container_id", threadID)
		q.Set("page_size", "50")
		q.Set("sort_type", "ByCreateTimeDesc")
		pageToken := ""
		for page := 0; maxPages == 0 || page < maxPages; page++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			items, more, next, err := s.fetchMessagePage(q, pageToken)
			if err != nil {
				return nil, fmt.Errorf("拉取话题回复失败: %w", threadHistoryError(err))
			}
			for _, item := range items {
				if item.Deleted || item.MessageID == "" || seenMsgIDs[item.MessageID] {
					continue
				}
				msg := s.parseFeishuMessage(item)
				messages = append(messages, msg)
				seenMsgIDs[msg.ID] = true
			}
			if !more || next == "" {
				break
			}
			if next == pageToken {
				return nil, fmt.Errorf("飞书话题回复分页令牌未更新")
			}
			pageToken = next
		}
	}

	s.expandMergeForwards(messages)
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].CreatedAt.Before(messages[j].CreatedAt) })
	return messages, nil
}

// FetchThreadIncremental 增量拉取话题消息：取 since（含该毫秒）之后的新消息。
// 飞书 thread 容器不支持 start_time（实测会被忽略，总是从话题最早的消息返回），升序只拉一页时
// 超过 50 条的话题永远拿不到新消息。所以按创建时间倒序从最新一页往回翻，翻到早于 since 的消息即停
// （最多 threadIncrementalMaxPages 页），再按升序返回。
// since 为零值时返回错误，避免把「从最早开始」当成增量。
// includeRoot 为 true 且本页没有根消息时，再请求一次根消息。
func (s *IMService) FetchThreadIncremental(threadID, rootMessageID string, since time.Time, includeRoot bool) ([]*model.Message, error) {
	if since.IsZero() {
		return nil, fmt.Errorf("增量拉取缺少起始时间")
	}
	if rootMessageID == "" && threadID == "" {
		return nil, nil
	}

	var messages []*model.Message
	seen := make(map[string]bool)

	if threadID != "" {
		q := url.Values{}
		q.Set("container_id_type", "thread")
		q.Set("container_id", threadID)
		q.Set("sort_type", "ByCreateTimeDesc")
		q.Set("page_size", strconv.Itoa(threadIncrementalPageSize))
		sinceMs := since.UnixMilli()  // 包含游标这一毫秒，便于合并边界消息的编辑
		var newest []rawFeishuMessage // 倒序收集
		pageToken := ""
		for page := 0; page < threadIncrementalMaxPages; page++ {
			items, hasMore, next, err := s.fetchMessagePage(q, pageToken)
			if err != nil {
				return nil, fmt.Errorf("增量拉取话题消息失败: %w", threadHistoryError(err))
			}
			reachedOld := false
			for _, item := range items {
				if ms, err := strconv.ParseInt(item.CreateTime, 10, 64); err == nil && ms < sinceMs {
					reachedOld = true
					break
				}
				newest = append(newest, item)
			}
			if reachedOld || !hasMore || next == "" {
				break
			}
			pageToken = next
		}
		for i := len(newest) - 1; i >= 0; i-- {
			item := newest[i]
			if item.Deleted || item.MessageID == "" || seen[item.MessageID] {
				continue
			}
			msg := s.parseFeishuMessage(item)
			messages = append(messages, msg)
			seen[msg.ID] = true
		}
	}

	if includeRoot && rootMessageID != "" && !seen[rootMessageID] {
		rootRaw, err := s.fetchRawMessage(rootMessageID)
		if err != nil {
			return nil, fmt.Errorf("拉取话题根消息失败: %w", threadHistoryError(err))
		}
		if rootRaw != nil && rootRaw.Deleted {
			return nil, ErrThreadDeleted
		}
		if rootRaw != nil && rootRaw.MessageID != "" && !seen[rootRaw.MessageID] {
			msg := s.parseFeishuMessage(*rootRaw)
			messages = append(messages, msg)
			seen[msg.ID] = true
		}
	}

	s.expandMergeForwards(messages)
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].CreatedAt.Before(messages[j].CreatedAt) })
	return messages, nil
}

// expandMergeForwards 对合并转发消息逐条拉取子消息并替换内容（失败保留占位，不影响其他消息）
func (s *IMService) expandMergeForwards(messages []*model.Message) {
	fetched := 0
	for _, m := range messages {
		if m == nil || m.MsgType != "merge_forward" || m.FeishuMsgID == "" {
			continue
		}
		if v, ok := s.mergeFwdCache.Load(m.FeishuMsgID); ok {
			m.Content = v.(string)
			continue
		}
		if fetched >= maxMergeForwardFetch {
			continue
		}
		fetched++
		content, err := s.fetchMergeForward(m.FeishuMsgID)
		if err != nil {
			log.Printf("⚠️ 拉取合并转发消息 %s 失败，保留占位: %v", m.FeishuMsgID, err)
			continue
		}
		s.mergeFwdCache.Store(m.FeishuMsgID, content)
		m.Content = content
	}
}

// FetchThreadLatest 只取话题内最新一条消息的 message_id 与创建时间（page_size=1，倒序），用于低频「有无新消息」检查，
// 不拉取完整内容。话题为空时返回 ("", 零值, nil)。
func (s *IMService) FetchThreadLatest(threadID string) (string, time.Time, error) {
	if threadID == "" {
		return "", time.Time{}, nil
	}
	q := url.Values{}
	q.Set("container_id_type", "thread")
	q.Set("container_id", threadID)
	q.Set("sort_type", "ByCreateTimeDesc")
	q.Set("page_size", "1")
	respBytes, err := s.client.DoUserRequest("GET", "/open-apis/im/v1/messages?"+q.Encode(), nil)
	if err != nil {
		return "", time.Time{}, err
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				MessageID  string `json:"message_id"`
				CreateTime string `json:"create_time"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return "", time.Time{}, fmt.Errorf("解析话题最新消息失败: %w", err)
	}
	if resp.Code != 0 {
		return "", time.Time{}, fmt.Errorf("查询话题最新消息接口错误 [code=%d]: %s", resp.Code, resp.Msg)
	}
	if len(resp.Data.Items) == 0 {
		return "", time.Time{}, nil
	}
	it := resp.Data.Items[0]
	var created time.Time
	if ms, err := strconv.ParseInt(it.CreateTime, 10, 64); err == nil {
		created = time.UnixMilli(ms)
	}
	return it.MessageID, created, nil
}

type rawFeishuMessage struct {
	ChatID         string `json:"chat_id"`
	Deleted        bool   `json:"deleted"`
	MessageID      string `json:"message_id"`
	RootID         string `json:"root_id"`
	ParentID       string `json:"parent_id"`
	ThreadID       string `json:"thread_id"`
	UpperMessageID string `json:"upper_message_id"` // 合并转发子消息：所属合并转发消息的 ID
	MsgType        string `json:"msg_type"`
	CreateTime     string `json:"create_time"`
	Sender         struct {
		ID         string `json:"id"`
		IDType     string `json:"id_type"`
		SenderType string `json:"sender_type"`
	} `json:"sender"`
	Body struct {
		Content string `json:"content"`
	} `json:"body"`
	Mentions []rawMention `json:"mentions"`
}

const (
	// maxMergeForwardDepth 合并转发嵌套渲染的最大层数
	maxMergeForwardDepth = 3
	// maxMergeForwardFetch 单次拉取话题时最多展开的合并转发消息数（每条需额外请求一次）
	maxMergeForwardFetch = 20
)

// replyToID 引用回复：parent_id 存在且不等于 root_id（话题内直接回复根消息时 parent_id == root_id）时返回 parent_id
func replyToID(raw rawFeishuMessage) string {
	if raw.ParentID == "" || raw.ParentID == raw.RootID || raw.ParentID == raw.MessageID {
		return ""
	}
	return raw.ParentID
}

// fetchMergeForward 拉取合并转发消息的子消息并渲染为引用块；子消息中的图片/文件用顶层容器 message_id 下载
func (s *IMService) fetchMergeForward(messageID string) (string, error) {
	items, err := fetchMessageItems(messageID, s.client.DoUserRequest)
	if err != nil {
		return "", err
	}
	return s.renderMergeForwardItems(messageID, items), nil
}

// renderMergeForwardItems 按 upper_message_id 组织子消息（支持嵌套合并转发），渲染为 Markdown 引用块
func (s *IMService) renderMergeForwardItems(topID string, items []rawFeishuMessage) string {
	children := make(map[string][]rawFeishuMessage)
	for _, it := range items {
		if it.MessageID == topID || it.UpperMessageID == "" {
			continue
		}
		children[it.UpperMessageID] = append(children[it.UpperMessageID], it)
	}
	var render func(parentID string, depth int) string
	render = func(parentID string, depth int) string {
		list := children[parentID]
		if len(list) == 0 || depth > maxMergeForwardDepth {
			return mergeForwardPlaceholder
		}
		out := make([]mergeForwardChild, 0, len(list))
		for _, it := range list {
			var content string
			if it.MsgType == "merge_forward" {
				content = render(it.MessageID, depth+1)
			} else {
				content = parseMessageBody(it.MsgType, it.Body.Content, topID, it.Mentions)
			}
			name, _ := s.senderDisplay(it)
			out = append(out, mergeForwardChild{SenderName: name, Content: content})
		}
		return renderMergeForward(out)
	}
	return render(topID, 1)
}

// senderDisplay 合并转发子消息的发送者显示名与类型（bot / user）
func (s *IMService) senderDisplay(raw rawFeishuMessage) (string, string) {
	snapshot := s.cfg.Snapshot()
	if raw.Sender.SenderType == "app" || (raw.Sender.ID != "" && raw.Sender.ID == snapshot.Feishu.BotUserID) || strings.Contains(raw.Sender.ID, "cli_") {
		name := snapshot.Feishu.BotName
		if name == "" {
			name = "呆呆鸟"
		}
		return name, "bot"
	}
	if s.userLookup != nil && raw.Sender.ID != "" {
		if name, _ := s.userLookup(raw.Sender.ID); name != "" {
			return name, "user"
		}
	}
	if raw.Sender.ID != "" && raw.Sender.ID == snapshot.Feishu.MyUserID && snapshot.Feishu.MyUserName != "" {
		return snapshot.Feishu.MyUserName, "user"
	}
	return "项目协作者", "user"
}

func (s *IMService) parseFeishuMessage(raw rawFeishuMessage) *model.Message {
	snapshot := s.cfg.Snapshot()
	msg := &model.Message{
		ID:          raw.MessageID,
		FeishuMsgID: raw.MessageID,
		SenderID:    raw.Sender.ID,
		MsgType:     raw.MsgType,
		ReplyTo:     replyToID(raw),
	}

	if ms, err := strconv.ParseInt(raw.CreateTime, 10, 64); err == nil {
		msg.CreatedAt = time.UnixMilli(ms)
	} else {
		msg.CreatedAt = time.Now()
	}

	// 判断 Sender
	if raw.MsgType == "system" {
		msg.SenderType = "system"
		msg.SenderName = "系统消息"
	} else if raw.Sender.SenderType == "app" || (raw.Sender.ID != "" && raw.Sender.ID == snapshot.Feishu.BotUserID) || strings.Contains(raw.Sender.ID, "cli_") {
		msg.SenderType = "bot"
		msg.SenderName = snapshot.Feishu.BotName
		if msg.SenderName == "" {
			msg.SenderName = "呆呆鸟"
		}
		msg.SenderAvatar = "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp"
	} else {
		msg.SenderType = "user"
		msg.SenderName = "项目协作者"
		// 不再写死某个人的 Open ID / 姓名 / 头像：名字与头像一律按 Open ID 反查（工作台成员、通讯录），
		// 只有反查不到时，才对配置里的「当前开发者」兜底用配置的名字。
		if snapshot.Feishu.MyUserID != "" && raw.Sender.ID == snapshot.Feishu.MyUserID && snapshot.Feishu.MyUserName != "" {
			msg.SenderName = snapshot.Feishu.MyUserName
		}
		if s.userLookup != nil {
			if name, avatar := s.userLookup(raw.Sender.ID); name != "" || avatar != "" {
				if name != "" {
					msg.SenderName = name
				}
				if avatar != "" {
					msg.SenderAvatar = avatar
				}
			}
		}
	}

	// 解析内容：卡片/富文本统一转为 Markdown 全量输出（不再拆分「思考过程」）
	msg.Content = parseMessageBody(raw.MsgType, raw.Body.Content, raw.MessageID, raw.Mentions)
	msg.MentionOpenIDs = mentionOpenIDs(raw.Mentions)
	if raw.MsgType == "interactive" && strings.Contains(msg.Content, cardFetchFailedText) {
		log.Printf("⚠️ 卡片消息 %s 仍为降级内容（未拿到完整卡片），已标注「%s」", raw.MessageID, cardFetchFailedText)
	}
	if raw.MsgType == "interactive" {
		msg.IsCard = true
		msg.CardTemplate = cardTemplate(raw.Body.Content)
	}

	return msg
}

// MaxResourceBytes 消息资源（图片/文件）下载大小上限
const MaxResourceBytes = 20 << 20

// DownloadMessageResource 以开发者本人身份下载消息中的图片/文件（GET /open-apis/im/v1/messages/{message_id}/resources/{file_key}?type=image|file）。
// 合并转发内的资源须传顶层容器 message_id；表情包不可下载。返回资源字节与飞书返回的 Content-Type。
func (s *IMService) DownloadMessageResource(messageID, key, typ string) ([]byte, string, error) {
	path, err := messageResourcePath(messageID, key, typ)
	if err != nil {
		return nil, "", err
	}
	data, ctype, err := s.client.DoUserRequestRaw("GET", path, MaxResourceBytes)
	if err != nil {
		return nil, "", fmt.Errorf("下载消息资源失败: %w", err)
	}
	return data, ctype, nil
}
