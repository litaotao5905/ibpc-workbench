package feishu

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// cardMsgContentTypeKey/Val 拉消息时要求返回完整卡片 JSON（列表接口与单条接口都支持）。
	// 不带该参数时，卡片 content 是「请升级至最新版本客户端，以查看内容」的降级内容。
	cardMsgContentTypeKey = "card_msg_content_type"
	cardMsgContentTypeVal = "user_card_content"

	// cardDegradedMarker 降级卡片里的提示文字（解析结果中不得出现）
	cardDegradedMarker = "请升级至最新版本客户端"
	// cardFetchFailedText 仍拿到降级卡片时的显示文字
	cardFetchFailedText = "[卡片内容获取失败]"
	// cardEmptyText 卡片里没有任何可读文字（只有按钮等）时的显示文字
	cardEmptyText = "[卡片消息]"
)

var sessionIDFilterRe = regexp.MustCompile(`(?i)^\s*(?:会话|session|session_id|uuid)[:\s]+[a-f0-9\-]{8,}\s*$`)

// cleanInternalSessionMetadata 去掉机器人卡片里的内部会话 ID 行（如「会话 d311fc5d-...」）
func cleanInternalSessionMetadata(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, l := range lines {
		if sessionIDFilterRe.MatchString(strings.TrimSpace(l)) {
			continue
		}
		kept = append(kept, l)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// parseMessageContent 把飞书消息 body.content 转为可直接渲染的 Markdown 文本（全量，不折叠、不截断）。
// 图片/文件输出为资源占位引用（消息 ID 为「本消息」占位，见 msgres.go），@ 占位未替换；
// 完整解析请用 parseMessageBody。
func parseMessageContent(msgType, rawContent string) string {
	if rawContent == "" {
		if msgType == "merge_forward" {
			return mergeForwardPlaceholder
		}
		return ""
	}
	switch msgType {
	case "text":
		var t struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(rawContent), &t); err == nil {
			return t.Text
		}
		return rawContent
	case "post":
		title, body := parsePostContent(rawContent)
		switch {
		case title != "" && body != "":
			return "### " + title + "\n\n" + body
		case title != "":
			return "### " + title
		case body != "":
			return body
		}
		return rawContent
	case "file":
		return fileMarkdown(jsonStringField(rawContent, "file_key"), jsonStringField(rawContent, "file_name"), "文件")
	case "image":
		return imageMarkdown(jsonStringField(rawContent, "image_key"))
	case "media":
		return "[视频] " + fileMarkdown(jsonStringField(rawContent, "file_key"), jsonStringField(rawContent, "file_name"), "视频文件")
	case "audio":
		return "[语音]"
	case "sticker":
		return "[表情]"
	case "share_chat":
		return "[群名片]"
	case "share_user":
		return "[个人名片]"
	case "share_calendar_event", "calendar", "general_calendar":
		if s := jsonStringField(rawContent, "summary"); s != "" {
			return "[日程] " + s
		}
		return "[日程]"
	case "location":
		if s := jsonStringField(rawContent, "name"); s != "" {
			return "[位置] " + s
		}
		return "[位置]"
	case "todo":
		return "[任务]"
	case "vote":
		if s := jsonStringField(rawContent, "topic"); s != "" {
			return "[投票] " + s
		}
		return "[投票]"
	case "hongbao":
		return "[红包]"
	case "video_chat":
		if s := jsonStringField(rawContent, "topic"); s != "" {
			return "[视频会议] " + s
		}
		return "[视频会议]"
	case "folder":
		if s := jsonStringField(rawContent, "file_name"); s != "" {
			return "[文件夹] " + s
		}
		return "[文件夹]"
	case "system":
		return parseSystemContent(rawContent)
	case "merge_forward":
		// 列表接口里只是占位内容，子消息由 IMService 单独拉取后渲染
		return mergeForwardPlaceholder
	case "interactive":
		return parseInteractiveCard(rawContent)
	}
	return fmt.Sprintf("[不支持的消息类型: %s]", msgType)
}

// parseMessageBody 完整解析一条消息：内容 → Markdown，@ 占位替换为姓名，资源引用绑定到 resMsgID（下载资源所用的消息 ID）
func parseMessageBody(msgType, rawContent, resMsgID string, mentions []rawMention) string {
	content := parseMessageContent(msgType, rawContent)
	if msgType == "text" || msgType == "post" {
		content = applyMentions(content, mentions)
	}
	return bindResourceMsgID(content, resMsgID)
}

func jsonStringField(raw, key string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// ---------------- 富文本（post） ----------------

// parsePostContent 解析飞书富文本帖子（兼容根节点 title/content 及 zh_cn 等语言包装），返回标题与 Markdown 正文。
// 每个段落单独一行，所有段落都输出；支持 text/a/at/img/media/emotion/code_block/md/hr 标签。
func parsePostContent(rawJSON string) (string, string) {
	if rawJSON == "" {
		return "", ""
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &root); err != nil {
		return "", rawJSON
	}

	title, _ := root["title"].(string)
	paragraphs := postGrid(root["content"])
	if len(paragraphs) == 0 {
		paragraphs = postGrid(root["content_v2"])
	}
	if len(paragraphs) == 0 {
		for _, langKey := range []string{"zh_cn", "zh-cn", "en_us", "en-us", "ja_jp"} {
			sub, ok := root[langKey].(map[string]any)
			if !ok {
				continue
			}
			if title == "" {
				title, _ = sub["title"].(string)
			}
			paragraphs = postGrid(sub["content"])
			if len(paragraphs) == 0 {
				paragraphs = postGrid(sub["content_v2"])
			}
			if len(paragraphs) > 0 {
				break
			}
		}
	}

	lines := make([]string, 0, len(paragraphs))
	for _, para := range paragraphs {
		var sb strings.Builder
		for _, el := range para {
			sb.WriteString(renderPostElement(el))
		}
		lines = append(lines, strings.TrimRight(sb.String(), " "))
	}
	return strings.TrimSpace(title), strings.TrimSpace(joinPostLines(lines))
}

var postListItemRe = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d{1,9}[.)])\s`)

// joinPostLines 段落逐行拼接；列表项后紧跟非列表段落时补一个空行，避免被 Markdown 当作列表项的延续行
func joinPostLines(lines []string) string {
	var sb strings.Builder
	for i, l := range lines {
		if i > 0 {
			sb.WriteString("\n")
			if postListItemRe.MatchString(lines[i-1]) && strings.TrimSpace(l) != "" && !postListItemRe.MatchString(l) {
				sb.WriteString("\n")
			}
		}
		sb.WriteString(l)
	}
	return sb.String()
}

// postGrid 把 content（段落数组，每段为元素数组）转为 [][]map
func postGrid(v any) [][]map[string]any {
	rows, ok := v.([]any)
	if !ok {
		return nil
	}
	res := make([][]map[string]any, 0, len(rows))
	for _, row := range rows {
		items, ok := row.([]any)
		if !ok {
			continue
		}
		para := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				para = append(para, m)
			}
		}
		res = append(res, para)
	}
	return res
}

func renderPostElement(el map[string]any) string {
	tag, _ := el["tag"].(string)
	str := func(k string) string {
		s, _ := el[k].(string)
		return s
	}
	switch tag {
	case "text":
		return applyPostStyle(str("text"), el["style"])
	case "md":
		return str("text")
	case "a":
		text, href := str("text"), str("href")
		if text == "" {
			text = href
		}
		if href == "" {
			return applyPostStyle(text, el["style"])
		}
		return applyPostStyle(fmt.Sprintf("[%s](%s)", escapeLinkText(text), escapeLinkURL(href)), el["style"])
	case "at":
		id := str("user_id")
		name := strings.TrimSpace(str("user_name"))
		switch {
		case id == "all" || id == "@_all":
			name = "所有人"
		case name == "" && strings.HasPrefix(id, "@_"):
			// 留给 applyMentions 按 mentions 替换为 @姓名
			return "**" + id + "** "
		case name == "":
			name = id
		}
		return "**@" + name + "** "
	case "img":
		return imageMarkdown(str("image_key"))
	case "media":
		return "[视频] " + fileMarkdown(str("file_key"), str("file_name"), "视频文件")
	case "emotion":
		if e := str("emoji_type"); e != "" {
			return "[" + e + "]"
		}
		return "[表情]"
	case "code_block":
		lang := strings.ToLower(strings.TrimSpace(str("language")))
		if lang == "plain_text" {
			lang = ""
		}
		code := strings.TrimRight(str("text"), "\n")
		fence := codeFence(code)
		return "\n" + fence + lang + "\n" + code + "\n" + fence + "\n"
	case "hr":
		return "\n\n---\n\n"
	}
	if s := str("text"); s != "" {
		return s
	}
	return str("content")
}

// applyPostStyle 把富文本 style（bold/italic/lineThrough/underline）转换为 Markdown 标记。
// 标记加在去掉首尾空白的文字两侧（「** x**」不会被识别为加粗），多行文字逐行加；Markdown 无下划线语法，underline 忽略。
func applyPostStyle(text string, style any) string {
	list, _ := style.([]any)
	if len(list) == 0 || strings.TrimSpace(text) == "" {
		return text
	}
	var open, closing string
	has := map[string]bool{}
	for _, s := range list {
		if v, ok := s.(string); ok {
			has[strings.ToLower(v)] = true
		}
	}
	if has["linethrough"] || has["line_through"] || has["strikethrough"] {
		open, closing = "~~"+open, closing+"~~"
	}
	if has["italic"] {
		open, closing = "*"+open, closing+"*"
	}
	if has["bold"] {
		open, closing = "**"+open, closing+"**"
	}
	if open == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" {
			continue
		}
		start := strings.Index(l, trimmed)
		lines[i] = l[:start] + open + trimmed + closing + l[start+len(trimmed):]
	}
	return strings.Join(lines, "\n")
}

// codeFence 选择比代码中最长连续反引号更长的围栏（至少 3 个）
func codeFence(code string) string {
	longest, run := 0, 0
	for _, r := range code {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	n := 3
	if longest >= n {
		n = longest + 1
	}
	return strings.Repeat("`", n)
}

// escapeLinkURL 转义 Markdown 链接地址中的空格与括号，避免链接被截断
func escapeLinkURL(href string) string {
	r := strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E")
	return r.Replace(strings.TrimSpace(href))
}

// ---------------- 交互卡片（interactive） ----------------

// parseInteractiveCard 递归提取卡片全部可读内容并输出 Markdown：
// header 标题（加粗一行）、markdown / div / lark_md / plain_text / note / column_set / collapsible_panel（展开内容全部输出）、
// hr→「---」、table→Markdown 表格、img→「[图片]」；按钮等交互组件忽略；未知 tag 递归找 content/text/elements。
// 兼容 JSON 2.0（body.elements）、JSON 1.0（elements）、i18n_elements 以及旧的二维 elements 简化格式。
// 若仍是「请升级至最新版本客户端」降级内容，返回 cardFetchFailedText。
func parseInteractiveCard(raw string) string {
	var card map[string]any
	if err := json.Unmarshal([]byte(raw), &card); err != nil {
		if strings.Contains(raw, cardDegradedMarker) {
			return cardFetchFailedText
		}
		return raw
	}

	var blocks []string
	if title := cardTitle(card); title != "" {
		blocks = append(blocks, "**"+title+"**")
	}

	elements := cardElements(card)
	titleBlocks := len(blocks)
	degraded := false
	if isLegacyGrid(elements) {
		// 旧/降级格式：elements 为二维数组（每行若干 text/img），逐行拼接；降级提示文字一律丢弃
		for _, row := range elements {
			items, _ := row.([]any)
			var sb strings.Builder
			for _, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				if tag, _ := m["tag"].(string); tag == "img" {
					continue // 降级格式里的图片只是占位图标
				}
				txt := renderCardElement(m)
				if strings.Contains(txt, cardDegradedMarker) {
					degraded = true
					continue
				}
				sb.WriteString(txt)
			}
			if line := strings.TrimSpace(sb.String()); line != "" {
				blocks = append(blocks, line)
			}
		}
	} else {
		blocks = append(blocks, renderCardElements(elements)...)
	}

	if degraded && len(blocks) == titleBlocks {
		// 降级内容里除了提示语没有任何正文：标注获取失败（有标题时保留标题）
		blocks = append(blocks, cardFetchFailedText)
	}
	content := cleanInternalSessionMetadata(strings.Join(nonEmpty(blocks), "\n\n"))
	if content == "" {
		return cardEmptyText
	}
	return content
}

func cardTemplate(raw string) string {
	type header struct {
		Template string `json:"template"`
	}
	var card struct {
		Header     header            `json:"header"`
		I18nHeader map[string]header `json:"i18n_header"`
	}
	if json.Unmarshal([]byte(raw), &card) == nil {
		if template := strings.TrimSpace(card.Header.Template); template != "" {
			return template
		}
		for _, locale := range i18nKeys {
			if template := strings.TrimSpace(card.I18nHeader[locale].Template); template != "" {
				return template
			}
		}
		locales := make([]string, 0, len(card.I18nHeader))
		for locale := range card.I18nHeader {
			locales = append(locales, locale)
		}
		sort.Strings(locales)
		for _, locale := range locales {
			if template := strings.TrimSpace(card.I18nHeader[locale].Template); template != "" {
				return template
			}
		}
	}
	return "blue"
}

// cardTitle 卡片标题：header.title（文本对象）/ i18n_header / 旧格式根级 title 字符串
func cardTitle(card map[string]any) string {
	if t, ok := card["title"].(string); ok && strings.TrimSpace(t) != "" {
		return strings.TrimSpace(t)
	}
	header, _ := card["header"].(map[string]any)
	if header == nil {
		if ih, ok := card["i18n_header"].(map[string]any); ok {
			header = pickI18n(ih)
		}
	}
	if header == nil {
		return ""
	}
	title := strings.TrimSpace(cleanCardMarkdown(textOf(header["title"])))
	if sub := strings.TrimSpace(cleanCardMarkdown(textOf(header["subtitle"]))); sub != "" {
		if title != "" {
			title += " · " + sub
		} else {
			title = sub
		}
	}
	return title
}

// cardElements 卡片正文元素：JSON 2.0 body.elements > JSON 1.0 elements > i18n_elements / body.i18n_elements
func cardElements(card map[string]any) []any {
	if body, ok := card["body"].(map[string]any); ok {
		if els, ok := body["elements"].([]any); ok && len(els) > 0 {
			return els
		}
		if ie, ok := body["i18n_elements"].(map[string]any); ok {
			if els, ok := pickI18nList(ie); ok {
				return els
			}
		}
	}
	if els, ok := card["elements"].([]any); ok && len(els) > 0 {
		return els
	}
	if ie, ok := card["i18n_elements"].(map[string]any); ok {
		if els, ok := pickI18nList(ie); ok {
			return els
		}
	}
	return nil
}

var i18nKeys = []string{"zh_cn", "zh-cn", "en_us", "en-us", "ja_jp"}

func pickI18n(m map[string]any) map[string]any {
	for _, k := range i18nKeys {
		if v, ok := m[k].(map[string]any); ok {
			return v
		}
	}
	for _, v := range m {
		if mv, ok := v.(map[string]any); ok {
			return mv
		}
	}
	return nil
}

func pickI18nList(m map[string]any) ([]any, bool) {
	for _, k := range i18nKeys {
		if v, ok := m[k].([]any); ok && len(v) > 0 {
			return v, true
		}
	}
	for _, v := range m {
		if lv, ok := v.([]any); ok && len(lv) > 0 {
			return lv, true
		}
	}
	return nil, false
}

// isLegacyGrid elements 的首个元素是数组（旧的二维简化格式）
func isLegacyGrid(elements []any) bool {
	if len(elements) == 0 {
		return false
	}
	_, ok := elements[0].([]any)
	return ok
}

func renderCardElements(els []any) []string {
	out := make([]string, 0, len(els))
	for _, el := range els {
		switch v := el.(type) {
		case map[string]any:
			if s := strings.TrimSpace(renderCardElement(v)); s != "" {
				out = append(out, s)
			}
		case []any:
			out = append(out, renderCardElements(v)...)
		case string:
			if s := strings.TrimSpace(v); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func joinBlocks(els any) string {
	list, _ := els.([]any)
	return strings.Join(renderCardElements(list), "\n\n")
}

// renderCardElement 渲染单个卡片组件为 Markdown 块
func renderCardElement(el map[string]any) string {
	tag, _ := el["tag"].(string)
	switch tag {
	case "markdown", "lark_md", "plain_text":
		if c, ok := el["content"].(string); ok {
			return cleanCardMarkdown(c)
		}
		return cleanCardMarkdown(textOf(el["text"]))
	case "text":
		// 旧格式行内文本
		if s, ok := el["text"].(string); ok {
			return s
		}
		return cleanCardMarkdown(textOf(el))
	case "a":
		text, _ := el["text"].(string)
		href, _ := el["href"].(string)
		if href == "" {
			return text
		}
		if text == "" {
			text = href
		}
		return fmt.Sprintf("[%s](%s)", text, href)
	case "at":
		name, _ := el["user_name"].(string)
		if name == "" {
			name, _ = el["user_id"].(string)
		}
		return "@" + name
	case "div":
		var parts []string
		if t := strings.TrimSpace(cleanCardMarkdown(textOf(el["text"]))); t != "" {
			parts = append(parts, t)
		}
		if fields, ok := el["fields"].([]any); ok {
			for _, f := range fields {
				fm, _ := f.(map[string]any)
				if fm == nil {
					continue
				}
				if t := strings.TrimSpace(cleanCardMarkdown(textOf(fm["text"]))); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	case "note":
		list, _ := el["elements"].([]any)
		var parts []string
		for _, it := range list {
			m, _ := it.(map[string]any)
			if m == nil {
				continue
			}
			if s := strings.TrimSpace(renderCardElement(m)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case "column_set":
		cols, _ := el["columns"].([]any)
		var parts []string
		for _, c := range cols {
			cm, _ := c.(map[string]any)
			if cm == nil {
				continue
			}
			if s := strings.TrimSpace(joinBlocks(cm["elements"])); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n\n")
	case "column", "form", "interactive_container":
		return joinBlocks(el["elements"])
	case "collapsible_panel":
		var parts []string
		if header, ok := el["header"].(map[string]any); ok {
			if t := strings.TrimSpace(cleanCardMarkdown(textOf(header["title"]))); t != "" {
				parts = append(parts, "**"+t+"**")
			}
		}
		if s := strings.TrimSpace(joinBlocks(el["elements"])); s != "" {
			parts = append(parts, s)
		}
		return strings.Join(parts, "\n\n")
	case "hr":
		return "---"
	case "table":
		return renderCardTable(el)
	case "media":
		key, _ := el["file_key"].(string)
		name, _ := el["file_name"].(string)
		return fileMarkdown(key, name, "视频文件")
	case "img", "image":
		key, _ := el["img_key"].(string)
		if key == "" {
			key, _ = el["image_key"].(string)
		}
		return imageMarkdown(key)
	case "img_combination":
		list, _ := el["img_list"].([]any)
		var parts []string
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				key, _ := m["img_key"].(string)
				parts = append(parts, imageMarkdown(key))
			}
		}
		if len(parts) == 0 {
			return "[图片]"
		}
		return strings.Join(parts, " ")
	case "chart":
		return "[图表]"
	case "button":
		return renderCardDocumentButton(el)
	case "action":
		return joinBlocks(el["actions"])
	case "select_static", "multi_select_static", "select_person", "multi_select_person",
		"overflow", "date_picker", "picker_time", "picker_datetime", "input", "checker":
		return "" // 交互组件里的文字忽略
	}
	// 未知组件：递归找 content / text / elements / columns
	if c, ok := el["content"].(string); ok && strings.TrimSpace(c) != "" {
		return cleanCardMarkdown(c)
	}
	if t := strings.TrimSpace(cleanCardMarkdown(textOf(el["text"]))); t != "" {
		return t
	}
	var parts []string
	for _, key := range []string{"elements", "columns"} {
		if s := strings.TrimSpace(joinBlocks(el[key])); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

// renderCardTable 卡片表格 → Markdown 表格（表头 display_name，行按 columns[].name 取值）
func renderCardTable(el map[string]any) string {
	cols, _ := el["columns"].([]any)
	type col struct{ name, title string }
	var cs []col
	for _, c := range cols {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		name, _ := cm["name"].(string)
		title, _ := cm["display_name"].(string)
		if title == "" {
			title = name
		}
		cs = append(cs, col{name: name, title: title})
	}
	if len(cs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("|")
	for _, c := range cs {
		sb.WriteString(" " + tableCell(c.title) + " |")
	}
	sb.WriteString("\n|")
	for range cs {
		sb.WriteString(" --- |")
	}
	rows, _ := el["rows"].([]any)
	for _, r := range rows {
		rm, _ := r.(map[string]any)
		if rm == nil {
			continue
		}
		sb.WriteString("\n|")
		for _, c := range cs {
			sb.WriteString(" " + tableCell(cellText(rm[c.name])) + " |")
		}
	}
	return sb.String()
}

// cellText 表格单元格取值：数组/对象取其中文本（如 options 类型取 text），数字转字符串
func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return cleanCardMarkdown(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s := strings.TrimSpace(cellText(it)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "、")
	case map[string]any:
		return cleanCardMarkdown(textOf(x))
	}
	return fmt.Sprint(v)
}

func tableCell(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.TrimSpace(s)
	if s == "" {
		return " "
	}
	return s
}

// textOf 取文本对象中的文字：字符串本身；对象优先 content，其次 text（可再嵌套）、name、i18n；数组逐项拼接
func textOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if c, ok := x["content"].(string); ok && c != "" {
			return c
		}
		if t, ok := x["text"]; ok {
			if s := textOf(t); s != "" {
				return s
			}
		}
		if n, ok := x["name"].(string); ok && n != "" {
			return n
		}
		if i18n, ok := x["i18n"].(map[string]any); ok {
			for _, k := range i18nKeys {
				if s, ok := i18n[k].(string); ok && s != "" {
					return s
				}
			}
		}
		if els, ok := x["elements"].([]any); ok {
			return strings.Join(renderCardElements(els), "\n")
		}
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s := strings.TrimSpace(textOf(it)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

var (
	cardFontTagRe  = regexp.MustCompile(`(?i)</?font[^>]*>`)
	cardTextTagRe  = regexp.MustCompile(`(?is)<text_tag[^>]*>(.*?)</text_tag>`)
	cardAtAllRe    = regexp.MustCompile(`(?i)<at\s+id\s*=\s*['"]?all['"]?\s*>\s*</at>`)
	cardAtRe       = regexp.MustCompile(`(?is)<at\s+[^>]*>(.*?)</at>`)
	cardDatetimeRe = regexp.MustCompile(`(?is)<local_datetime[^>]*>(.*?)</local_datetime>`)
	cardMdImageRe  = regexp.MustCompile(`!\[([^\]\n]*)\]\((img_[A-Za-z0-9_\-]+)\)`)
)

// cleanCardMarkdown 去掉卡片 Markdown 中前端无法渲染的飞书扩展标签（保留其中文字）
func cleanCardMarkdown(s string) string {
	if strings.Contains(s, "](img_") {
		// 卡片 Markdown 图片语法 ![说明](img_key) → 资源占位引用
		s = cardMdImageRe.ReplaceAllString(s, "![$1]("+resScheme+ResTypeImage+"/"+resSelfMsgID+"/$2)")
	}
	if !strings.Contains(s, "<") {
		return s
	}
	s = cardFontTagRe.ReplaceAllString(s, "")
	s = cardTextTagRe.ReplaceAllString(s, "$1")
	s = cardAtAllRe.ReplaceAllString(s, "@所有人")
	s = cardAtRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := cardAtRe.FindStringSubmatch(m)
		if len(sub) > 1 && strings.TrimSpace(sub[1]) != "" {
			return "@" + strings.TrimSpace(sub[1])
		}
		return "@用户"
	})
	s = cardDatetimeRe.ReplaceAllString(s, "$1")
	return s
}

func nonEmpty(in []string) []string {
	out := in[:0]
	for _, s := range in {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}
