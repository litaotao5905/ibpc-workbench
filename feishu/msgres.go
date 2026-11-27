package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// ---------------- 消息资源（图片 / 文件）占位引用 ----------------
//
// 解析层不知道消息所属会话，因此图片/文件统一输出占位引用：
//   feishu-res://image/<message_id>/<key>
//   feishu-res://file/<message_id>/<key>?name=<URL 编码的文件名>
// 解析单条消息时先用 resSelfMsgID（"_"）占位，由 bindResourceMsgID 绑定为「下载资源所用的消息 ID」
// （合并转发的子消息必须用顶层容器消息 ID 下载）；service 层输出前再用 RewriteResourceRefs 改写为本地代理地址。

const (
	resScheme    = "feishu-res://"
	resSelfMsgID = "_"

	// ResTypeImage / ResTypeFile 资源下载类型（飞书 resources 接口的 type 参数）
	ResTypeImage = "image"
	ResTypeFile  = "file"
)

// resKeyRe 消息 ID 与资源 key 的合法字符（飞书 om_ / img_v3_ / file_v3_ 等）
var resKeyRe = regexp.MustCompile(`^[A-Za-z0-9_\-.~]{1,256}$`)

// resRefRe 匹配占位引用：1=类型 2=消息 ID 3=key 4=URL 编码的文件名（可选）
var resRefRe = regexp.MustCompile(`feishu-res://(image|file)/([A-Za-z0-9_\-.~]+)/([A-Za-z0-9_\-.~]+)(?:\?name=([A-Za-z0-9_\-.~%+]*))?`)

// ValidResourceID 消息 ID / 资源 key 是否只含安全字符
func ValidResourceID(s string) bool {
	return s != "." && s != ".." && resKeyRe.MatchString(s)
}

func resRef(typ, key string) string {
	return resScheme + typ + "/" + resSelfMsgID + "/" + key
}

// imageMarkdown 图片占位 Markdown；key 非法时退化为文字占位
func imageMarkdown(key string) string {
	key = strings.TrimSpace(key)
	if !ValidResourceID(key) {
		return "[图片]"
	}
	return "![图片](" + resRef(ResTypeImage, key) + ")"
}

// fileMarkdown 文件下载链接 Markdown「📎 文件名」；key 非法时只显示文件名
func fileMarkdown(key, name, fallback string) string {
	key = strings.TrimSpace(key)
	name = strings.TrimSpace(name)
	label := name
	if label == "" {
		label = fallback
	}
	if !ValidResourceID(key) {
		return "📎 " + label
	}
	ref := resRef(ResTypeFile, key)
	if name != "" {
		ref += "?name=" + url.QueryEscape(name)
	}
	return "[📎 " + escapeLinkText(label) + "](" + ref + ")"
}

// bindResourceMsgID 把占位引用中的「本消息」绑定为实际下载用的消息 ID
func bindResourceMsgID(content, msgID string) string {
	if msgID == "" || !ValidResourceID(msgID) || !strings.Contains(content, resScheme) {
		return content
	}
	for _, typ := range []string{ResTypeImage, ResTypeFile} {
		content = strings.ReplaceAll(content, resScheme+typ+"/"+resSelfMsgID+"/", resScheme+typ+"/"+msgID+"/")
	}
	return content
}

// RewriteResourceRefs 把内容中的全部占位引用替换为 fn 返回的地址（fn 参数：类型、消息 ID、key、解码后的文件名）
func RewriteResourceRefs(content string, fn func(typ, msgID, key, name string) string) string {
	if !strings.Contains(content, resScheme) {
		return content
	}
	return resRefRe.ReplaceAllStringFunc(content, func(m string) string {
		sub := resRefRe.FindStringSubmatch(m)
		if len(sub) < 5 {
			return m
		}
		name, err := url.QueryUnescape(sub[4])
		if err != nil {
			name = ""
		}
		return fn(sub[1], sub[2], sub[3], name)
	})
}

// ContentHasResource 消息内容中是否引用了该资源（类型、消息 ID、key 完全一致），用于资源代理接口的归属校验
func ContentHasResource(content, typ, msgID, key string) bool {
	if !strings.Contains(content, resScheme) {
		return false
	}
	for _, sub := range resRefRe.FindAllStringSubmatch(content, -1) {
		if sub[1] == typ && sub[2] == msgID && sub[3] == key {
			return true
		}
	}
	return false
}

// escapeLinkText 转义 Markdown 链接文字中的特殊字符
func escapeLinkText(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", "\n", " ")
	return r.Replace(s)
}

// ---------------- @ 提及 ----------------

// rawMention 消息列表 / 事件里的 mentions 条目。
// id 在列表接口常为字符串 "ou_..."，在事件里多为对象 {"open_id":"ou_..."}，用 RawMessage 兼容两者。
type rawMention struct {
	Key  string          `json:"key"`
	Name string          `json:"name"`
	ID   json.RawMessage `json:"id"`
}

// mentionOpenID 解析 mentions[].id：兼容 "ou_..." 字符串与 {"open_id":"ou_..."}；@_all/all 返回空。
func mentionOpenID(raw json.RawMessage) string {
	raw = bytesTrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return normalizeMentionOpenID(asString)
	}
	var asObj struct {
		OpenID string `json:"open_id"`
	}
	if err := json.Unmarshal(raw, &asObj); err == nil {
		return normalizeMentionOpenID(asObj.OpenID)
	}
	return ""
}

func normalizeMentionOpenID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || id == "all" || id == "@_all" || strings.EqualFold(id, "all") {
		return ""
	}
	return id
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// mentionOpenIDs 从 mentions 提取去重后的 open_id（跳过 @_all/all）
func mentionOpenIDs(mentions []rawMention) []string {
	if len(mentions) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(mentions))
	out := make([]string, 0, len(mentions))
	for _, m := range mentions {
		key := strings.TrimSpace(m.Key)
		name := strings.TrimSpace(m.Name)
		if key == "@_all" || strings.EqualFold(strings.TrimPrefix(key, "@"), "all") ||
			strings.EqualFold(name, "所有人") || strings.EqualFold(name, "all") {
			continue
		}
		id := mentionOpenID(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// applyMentions 把 @_user_N / @_all 占位替换为 @姓名（长 key 先替换，避免 @_user_1 误伤 @_user_10）
func applyMentions(content string, mentions []rawMention) string {
	if !strings.Contains(content, "@_") {
		return content
	}
	ms := make([]rawMention, 0, len(mentions))
	for _, m := range mentions {
		if strings.HasPrefix(m.Key, "@_") {
			ms = append(ms, m)
		}
	}
	sort.SliceStable(ms, func(i, j int) bool { return len(ms[i].Key) > len(ms[j].Key) })
	for _, m := range ms {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = "用户"
		}
		content = strings.ReplaceAll(content, m.Key, "@"+name)
	}
	return strings.ReplaceAll(content, "@_all", "@所有人")
}

// ---------------- 系统消息 ----------------

// systemPhrases 常见系统消息英文模板 → 中文（变量占位保留，随后统一替换）
var systemPhrases = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\{(\w+)\} invited \{(\w+)\} to the group\.?`), "{$1} 邀请 {$2} 加入了群聊。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} invited \{(\w+)\} to the chat\.?`), "{$1} 邀请 {$2} 加入了群聊。"},
	{regexp.MustCompile(`(?i)New members can view all chat history\.?`), "新成员可查看全部历史消息。"},
	{regexp.MustCompile(`(?i)New members can view chat history\.?`), "新成员可查看历史消息。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} removed \{(\w+)\} from the (?:group|chat)\.?`), "{$1} 将 {$2} 移出了群聊。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} (?:left|has left) the (?:group|chat)\.?`), "{$1} 退出了群聊。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} (?:joined|has joined) the (?:group|chat)(?: via [^.]*)?\.?`), "{$1} 加入了群聊。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} (?:created|has created) the (?:group|chat)\.?`), "{$1} 创建了群聊。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} changed the group name to \{(\w+)\}\.?`), "{$1} 将群名称修改为 {$2}。"},
	{regexp.MustCompile(`(?i)\{(\w+)\} (?:recalled|withdrew) a message\.?`), "{$1} 撤回了一条消息。"},
}

var systemVarRe = regexp.MustCompile(`\{(\w+)\}`)

// parseSystemContent 渲染系统消息：template 中的 {变量} 用同名字段替换（数组用「、」连接），常见英文模板翻译为中文
func parseSystemContent(raw string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "[系统消息]"
	}
	tpl, _ := m["template"].(string)
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		if t := strings.TrimSpace(textOf(m["divider_text"])); t != "" {
			return t
		}
		return "[系统消息]"
	}
	for _, p := range systemPhrases {
		tpl = p.re.ReplaceAllString(tpl, p.repl)
	}
	out := systemVarRe.ReplaceAllStringFunc(tpl, func(v string) string {
		name := v[1 : len(v)-1]
		val, ok := m[name]
		if !ok {
			return v
		}
		switch x := val.(type) {
		case string:
			return x
		case []any:
			parts := make([]string, 0, len(x))
			for _, it := range x {
				if s := strings.TrimSpace(textOrString(it)); s != "" {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, "、")
		default:
			if s := strings.TrimSpace(textOf(x)); s != "" {
				return s
			}
			return fmt.Sprint(x)
		}
	})
	out = strings.TrimSpace(strings.ReplaceAll(out, "。 ", "。"))
	if out == "" {
		return "[系统消息]"
	}
	return out
}

func textOrString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return textOf(v)
}

// ---------------- 合并转发 ----------------

// mergeForwardChild 合并转发中的一条子消息（已解析为 Markdown）
type mergeForwardChild struct {
	SenderName string
	Content    string
}

// renderMergeForward 把合并转发的子消息渲染为引用块：「> **发送者**: 内容」，子消息之间空一行
func renderMergeForward(children []mergeForwardChild) string {
	if len(children) == 0 {
		return mergeForwardPlaceholder
	}
	var sb strings.Builder
	sb.WriteString("**[合并转发] 聊天记录**\n")
	for i, c := range children {
		if i > 0 {
			sb.WriteString(">\n")
		}
		name := strings.TrimSpace(c.SenderName)
		if name == "" {
			name = "未知成员"
		}
		lines := strings.Split(strings.TrimSpace(c.Content), "\n")
		if mfBlockStartRe.MatchString(lines[0]) {
			// 代码块、图片、列表、嵌套转发等块级内容另起一行，避免与发送者同行时语法失效
			sb.WriteString("> **" + escapeLinkText(name) + "**:\n")
		} else {
			sb.WriteString("> **" + escapeLinkText(name) + "**: " + lines[0] + "\n")
			lines = lines[1:]
		}
		for _, l := range lines {
			sb.WriteString("> " + l + "\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

const mergeForwardPlaceholder = "[合并转发的聊天记录]"

// mfBlockStartRe 以块级 Markdown 语法开头的内容（合并转发中需另起一行）
var mfBlockStartRe = regexp.MustCompile(`^(?:` + "```" + `|~~~|!\[|#{1,6}\s|[-*+]\s|\d{1,9}[.)]\s|>|\||\*\*\[合并转发\])`)

var (
	plainImageRe = regexp.MustCompile(`!\[[^\]\n]*\]\([^)\s]*\)`)
	plainLinkRe  = regexp.MustCompile(`\[((?:\\.|[^\]\\\n])*)\]\([^)\s]*\)`)
)

// plainTextLine 把一行 Markdown 转为纯文字（图片→[图片]、链接→文字、去掉加粗/删除线标记与转义符），用于话题标题
func plainTextLine(s string) string {
	s = plainImageRe.ReplaceAllString(s, "[图片]")
	s = plainLinkRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "~~", "", `\[`, "[", `\]`, "]", `\*`, "*", `\_`, "_", "\\`", "`", `\\`, `\`).Replace(s)
	return strings.TrimSpace(s)
}
