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
	mergeFwdCache sync.Map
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
		client: client,
		cfg:    cfg,
	}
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
// tenant_access_token would check the bot instead and must never be used here.
func (s *IMService) IsInChat(chatID string)(bool,error) {
 if !ValidLinkToken(chatID){return false,fmt.Errorf("飞书群 ID 无效")}
 path:="/open-apis/im/v1/chats/"+url.PathEscape(chatID)+"/members/is_in_chat"
 b,err:=s.client.DoUserRequest("GET",path,nil)
 if err!=nil{return false,err}
 data,err:=parseEnvelope(b,"确认本人是否在飞书群")
 if err!=nil{return false,err}
 var d struct{IsInChat *bool `json:"is_in_chat"`}
 if err:=json.Unmarshal(data,&d);err!=nil||d.IsInChat==nil{
  return false,fmt.Errorf("飞书群成员验证返回值缺失")
 }
 return *d.IsInChat,nil
}

// IsInChatWithToken uses a token already bound to the login user's OpenID.
// It does NOT touch the process-wide actor identity or actorMu. Feishu itself
// evaluates membership for that user. Caller must validate token ownership
// and expiry; use the legacy actor path only when a refresh is required.
func (s *IMService) IsInChatWithToken(chatID, accessToken string) (bool, error) {
 if !ValidLinkToken(chatID) || accessToken=="" {return false,fmt.Errorf("飞书群校验参数无效")}
 path:="/open-apis/im/v1/chats/"+url.PathEscape(chatID)+"/members/is_in_chat"
 b,err:=s.client.DoRequestWithToken("GET",path,nil,accessToken)
 if err!=nil{return false,err}
 // Some Feishu endpoints respond HTTP 200 with a nonzero token code.
 // Route those through the normal refresh path instead of treating the
 // result as missing membership.
 if bodyTokenInvalid(b){return false,ErrUserAuthExpired}
 data,err:=parseEnvelope(b,"确认本人是否在飞书群")
 if err!=nil{return false,err}
 var d struct{IsInChat *bool `json:"is_in_chat"`}
 if err:=json.Unmarshal(data,&d);err!=nil||d.IsInChat==nil{
   return false,fmt.Errorf("飞书群成员验证返回值缺失")
 }
 return *d.IsInChat,nil
}

// ChatInfo 飞书群（项目关联协同群时供选择）
type ChatInfo struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// ListChats 当前身份（请求已装载登录人的个人令牌）所在的飞书群，最多翻 20 页。
func (s *IMService) ListChats() ([]ChatInfo, error) {
	out := make([]ChatInfo, 0)
	pageToken := ""
	for page := 0; page < 20; page++ {
		q := url.Values{}
		q.Set("page_size", "100")
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		respBytes, err := s.client.DoUserRequest("GET", "/open-apis/im/v1/chats?"+q.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("查询飞书群列表失败: %w", err)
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
			return nil, fmt.Errorf("解析飞书群列表失败: %w", err)
		}
		if resp.Code != 0 {
			return nil, fmt.Errorf("查询飞书群列表接口错误 [code=%d]: %s", resp.Code, resp.Msg)
		}
		out = append(out, resp.Data.Items...)
		if !resp.Data.HasMore || resp.Data.PageToken == "" {
			break
		}
		pageToken = resp.Data.PageToken
	}
	return out, nil
}

// DispatchTaskTopic 以开发者本人身份在 iBPC 呆呆鸟协同群发起一个话题帖子（task 可为 nil，表示通用协同）。
// 消息只包含开发项编号/标题/功能菜单/备注等非敏感信息与用户指令；开发机与 Git 连接信息只以私密文档链接形式出现，
// 正文中不得出现 IP、账号、密码、Token、仓库地址、分支等任何连接信息。成功后返回 message_id 和 thread_id。
//
// initiatorName 是发起这次话题的登录人姓名（通用协同话题会写进「【发起人】」），不再取配置里的全局姓名。
func (s *IMService) DispatchTaskTopic(task *model.Task, convTitle, initialPrompt string, secureDoc *SecureDocResult, initiatorName string, repoNames ...string) (messageID, threadID string, err error) {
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
		postTitle = fmt.Sprintf("【%s】%s", task.Code, convTitle)
	} else if task != nil && task.CodeHidden && strings.TrimSpace(task.Title) != "" {
		// 动态序号模式：编号会随表格变化，话题标题改用开发项名称
		short := []rune(strings.TrimSpace(task.Title))
		if len(short) > 14 {
			short = short[:14]
		}
		postTitle = fmt.Sprintf("【%s】%s", string(short), convTitle)
	} else {
		if strings.HasPrefix(convTitle, "【") {
			postTitle = convTitle
		} else {
			postTitle = fmt.Sprintf("【通用协同】%s", convTitle)
		}
	}

	contentParagraphs := buildTopicParagraphs(task, convTitle, initialPrompt, secureDoc, strings.TrimSpace(initiatorName), repoNames...)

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

// buildTopicParagraphs 构建话题首条富文本（post）段落。只使用任务的非敏感字段、用户指令和私密文档 ID（纯文本）。
// myName 是发起人姓名（登录人），仅通用协同话题会写出来。
// repoNames 是本次涉及的仓库显示名（只写名称，地址与凭据只在私密文档里），仅在附带私密文档时写出。
func buildTopicParagraphs(task *model.Task, convTitle, initialPrompt string, secureDoc *SecureDocResult, myName string, repoNames ...string) [][]map[string]interface{} {
	var paragraphs [][]map[string]interface{}
	text := func(t string) map[string]interface{} {
		return map[string]interface{}{"tag": "text", "text": t}
	}

	// 段落 1: 开发项基础信息
	var p1 []map[string]interface{}
	if task != nil {
		if !task.CodeHidden {
			p1 = append(p1, text(fmt.Sprintf("📌 【开发编号】：%s\n", task.Code)))
		}
		p1 = append(p1, text(fmt.Sprintf("🏷️ 【任务名称】：%s\n", task.Title)))
		if task.Module != "" {
			p1 = append(p1, text(fmt.Sprintf("🧩 【功能菜单】：%s\n", task.Module)))
		}
		if task.Priority != "" {
			p1 = append(p1, text(fmt.Sprintf("⚡ 【优先级】：%s  |  【当前状态】：%s\n", task.Priority, task.Status)))
		} else {
			p1 = append(p1, text(fmt.Sprintf("⚡ 【当前状态】：%s\n", task.Status)))
		}
		if task.Assignee != "" {
			p1 = append(p1, text(fmt.Sprintf("👤 【负责人】：%s\n", task.Assignee)))
		}
		p1 = append(p1, text(fmt.Sprintf("💬 【会话主题】：%s\n", convTitle)))
		if task.FSDocURL != "" {
			docName := task.FSDocName
			if docName == "" {
				docName = "点击查阅 FS 功能设计文档"
			}
			p1 = append(p1,
				text("📑 【FS功能规格文档】："),
				map[string]interface{}{"tag": "a", "href": task.FSDocURL, "text": "📄 " + docName},
				text("\n"),
			)
		}
	} else {
		p1 = append(p1,
			text("📌 【会话类型】：通用协同 / 自由问答\n"),
			text(fmt.Sprintf("💬 【会话主题】：%s\n", convTitle)),
		)
		if myName != "" {
			p1 = append(p1, text(fmt.Sprintf("👤 【发起人】：%s\n", myName)))
		}
	}
	paragraphs = append(paragraphs, p1)

	// 段落 2: 备注与用户指令
	var p2 []map[string]interface{}
	if task != nil && strings.TrimSpace(task.Description) != "" {
		p2 = append(p2, text(fmt.Sprintf("📝 【备注】：\n%s\n", task.Description)))
	}
	if strings.TrimSpace(initialPrompt) != "" {
		p2 = append(p2, text(fmt.Sprintf("🎯 【协同目标与指令】：\n%s\n", initialPrompt)))
	}
	if len(p2) > 0 {
		paragraphs = append(paragraphs, p2)
	}

	// 段落 3: 私密文档引用。只发文档 ID（纯文本），绝不发文档链接：
	// 飞书会把消息里的云文档链接识别成可点击的文档卡片，并展开内容预览，权限就不可控了
	// （实际发生过：预览把文档里的密码展示给了群里的人）。连接信息本身只在发起人本人的私密文档里。
	if secureDoc != nil && strings.TrimSpace(secureDoc.DocToken) != "" {
		p3 := []map[string]interface{}{
			text("🔒 开发机与 Git 连接信息已写入发起人的私密云文档（仅本人可见，已关闭链接分享）。请以发起人本人的身份读取，切勿在群内回显其中任何内容。\n"),
		}
		var names []string
		for _, n := range repoNames {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			p3 = append(p3, text(fmt.Sprintf("📦 【本次涉及仓库】：%s（地址与凭据见私密文档中同名条目）\n", strings.Join(names, "、"))))
		}
		p3 = append(p3, text(fmt.Sprintf("私密文档 ID（纯文本，非链接）：%s", strings.TrimSpace(secureDoc.DocToken))))
		paragraphs = append(paragraphs, p3)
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
	// 默认返回的卡片 content 是「请升级至最新版本客户端」降级内容，必须显式要求完整卡片 JSON
	q.Set(cardMsgContentTypeKey, cardMsgContentTypeVal)
	if pageToken != "" {
		q.Set("page_token", pageToken)
	} else {
		q.Del("page_token")
	}
	respBytes, err := s.client.DoUserRequest("GET", "/open-apis/im/v1/messages?"+q.Encode(), nil)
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

// fetchRawMessage 拉取单条消息。消息不存在时返回 (nil, nil)。
func (s *IMService) fetchRawMessage(messageID string) (*rawFeishuMessage, error) {
	if messageID == "" {
		return nil, nil
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s?%s=%s", url.PathEscape(messageID), cardMsgContentTypeKey, cardMsgContentTypeVal)
	respBytes, err := s.client.DoUserRequest("GET", path, nil)
	if err != nil {
		return nil, err
	}
	var rawResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []rawFeishuMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &rawResp); err != nil {
		return nil, fmt.Errorf("解析消息失败: %w", err)
	}
	if rawResp.Code != 0 {
		return nil, &apiError{Code: rawResp.Code, Msg: rawResp.Msg}
	}
	if len(rawResp.Data.Items) == 0 {
		return nil, nil
	}
	item := rawResp.Data.Items[0]
	return &item, nil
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
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s?%s=%s", url.PathEscape(messageID), cardMsgContentTypeKey, cardMsgContentTypeVal)
	respBytes, err := s.client.DoUserRequest("GET", path, nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []rawFeishuMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return "", fmt.Errorf("解析合并转发消息失败: %w", err)
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("拉取合并转发消息接口错误 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return s.renderMergeForwardItems(messageID, resp.Data.Items), nil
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
	} else if raw.Sender.SenderType == "app" || raw.Sender.ID == snapshot.Feishu.BotUserID || strings.Contains(raw.Sender.ID, "cli_") {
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
	if raw.MsgType == "interactive" && strings.Contains(msg.Content, cardFetchFailedText) {
		log.Printf("⚠️ 卡片消息 %s 仍为降级内容（未拿到完整卡片），已标注「%s」", raw.MessageID, cardFetchFailedText)
	}
	if raw.MsgType == "interactive" {
		msg.IsCard = true
		msg.CardTemplate = "blue"
	}

	return msg
}

// MaxResourceBytes 消息资源（图片/文件）下载大小上限
const MaxResourceBytes = 20 << 20

// DownloadMessageResource 以开发者本人身份下载消息中的图片/文件（GET /open-apis/im/v1/messages/{message_id}/resources/{file_key}?type=image|file）。
// 合并转发内的资源须传顶层容器 message_id；表情包不可下载。返回资源字节与飞书返回的 Content-Type。
func (s *IMService) DownloadMessageResource(messageID, key, typ string) ([]byte, string, error) {
	if !ValidResourceID(messageID) || !ValidResourceID(key) {
		return nil, "", fmt.Errorf("非法的消息 ID 或资源 key")
	}
	if typ != ResTypeImage && typ != ResTypeFile {
		return nil, "", fmt.Errorf("不支持的资源类型: %s", typ)
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s/resources/%s?type=%s",
		url.PathEscape(messageID), url.PathEscape(key), url.QueryEscape(typ))
	data, ctype, err := s.client.DoUserRequestRaw("GET", path, MaxResourceBytes)
	if err != nil {
		return nil, "", fmt.Errorf("下载消息资源失败: %w", err)
	}
	return data, ctype, nil
}
