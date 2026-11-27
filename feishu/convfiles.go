package feishu

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---------------- 会话「文件」页签：从已同步的消息内容里识别飞书云文档链接与附件 ----------------

// ConvFileKind 文件条目大类
const (
	ConvFileLink  = "link"  // 飞书云文档链接
	ConvFileFile  = "file"  // 文件附件
	ConvFileImage = "image" // 图片消息
)

// ConvFile 会话里出现过的一个文件 / 链接（同一链接、同一附件合并为一条，时间取最近一次）
type ConvFile struct {
	Kind string `json:"kind"`
	// Type 图标类型：链接为 docx/doc/sheet/bitable/wiki/slides/mindnote/file/folder；
	// 附件为 image/pdf/excel/word/ppt/zip/text/video/audio/file
	Type string `json:"type"`
	Name string `json:"name"`
	// URL 链接为规范化后的飞书地址；附件为资源占位引用 feishu-res://…（service 层改写为下载代理地址）
	URL         string    `json:"url"`
	ResType     string    `json:"res_type,omitempty"`
	ResMsgID    string    `json:"res_msg_id,omitempty"`
	ResKey      string    `json:"res_key,omitempty"`
	MessageID   string    `json:"message_id"` // 最近一次出现的消息（前端定位用：本地消息 ID，没有时为飞书消息 ID）
	SenderName  string    `json:"sender_name"`
	SenderType  string    `json:"sender_type,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	Occurrences int       `json:"occurrences"`
}

// FileSourceMessage 识别所需的消息字段（避免依赖 model 包）
type FileSourceMessage struct {
	ID         string
	SenderName string
	SenderType string
	Content    string
	CreatedAt  time.Time
}

var feishuDocKinds = map[string]string{
	"docx": "docx", "docs": "doc", "doc": "doc", "sheets": "sheet", "sheet": "sheet", "base": "bitable", "bitable": "bitable",
	"file": "file", "slides": "slides", "mindnote": "mindnote", "mindnotes": "mindnote", "wiki": "wiki",
}

// urlCandRe 正文里的 http(s) 地址：只取 ASCII 的 host + path（query/hash 规范化时本就丢弃），
// 不含括号，避免把 Markdown 的 ")" 或紧随其后的中文吞进来
var urlCandRe = regexp.MustCompile(`https?://[A-Za-z0-9.\-]+(?::[0-9]+)?(?:/[A-Za-z0-9_\-./~%!$&'*+,;=:@]*)?`)

// mdLinkRe Markdown 链接 [文字](地址)：用于拿链接文字当名称兜底
var mdLinkRe = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\((https?://[^)\s]+)\)`)

// IsFeishuDocHost 飞书 / Lark 域名
func IsFeishuDocHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "feishu.cn" || h == "larkoffice.com" {
		return true
	}
	for _, s := range []string{".feishu.cn", ".feishu.net", ".larksuite.com", ".larkoffice.com"} {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// NormalizeFeishuDocURL 识别飞书云文档地址并规范化（小写 host、https、只保留到 token、去掉 query/hash 与尾部路径）。
// 返回规范化地址与类型；不是飞书云文档返回 false。
func NormalizeFeishuDocURL(raw string) (string, string, bool) {
	raw = strings.TrimRight(strings.TrimSpace(raw), ".,;:!?'*")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", "", false
	}
	host := strings.ToLower(u.Host)
	if !IsFeishuDocHost(u.Hostname()) {
		return "", "", false
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	build := func(typ string, parts ...string) (string, string, bool) {
		return "https://" + host + "/" + strings.Join(parts, "/"), typ, true
	}
	if len(seg) >= 3 && seg[0] == "drive" && validLinkToken(seg[2]) {
		switch seg[1] {
		case "folder":
			return "", "", false // 文件夹不列入文件页签
		case "file":
			return build("file", seg[0], seg[1], seg[2])
		}
	}
	// /wiki/settings/xxx、/docx/xxx 等；/sheets/xxx 之类
	if len(seg) >= 2 {
		if typ, ok := feishuDocKinds[seg[0]]; ok && validLinkToken(seg[1]) && seg[1] != "settings" {
			return build(typ, seg[0], seg[1])
		}
	}
	return "", "", false
}

// fileTypeByName 附件按扩展名归类（图标用）
func fileTypeByName(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "bmp", "heic", "svg", "avif", "ico":
		return "image"
	case "pdf":
		return "pdf"
	case "xls", "xlsx", "xlsm", "csv", "et":
		return "excel"
	case "doc", "docx", "wps", "rtf", "odt":
		return "word"
	case "ppt", "pptx", "key", "odp":
		return "ppt"
	case "zip", "rar", "7z", "tar", "gz", "tgz":
		return "zip"
	case "txt", "md", "log", "json", "xml", "yaml", "yml", "html", "sql":
		return "text"
	case "mp4", "mov", "avi", "mkv", "webm":
		return "video"
	case "mp3", "wav", "m4a", "aac", "ogg":
		return "audio"
	}
	return "file"
}

func unescapeMDText(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		if !esc && r == '\\' {
			esc = true
			continue
		}
		esc = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ExtractMessageFiles 识别一条消息内容里的飞书云文档链接与附件（同一消息内已去重，保持出现顺序）
func ExtractMessageFiles(content string) []ConvFile {
	var out []ConvFile
	seen := map[string]bool{}

	// 1. 附件 / 图片（占位引用）
	if strings.Contains(content, resScheme) {
		for _, sub := range resRefRe.FindAllStringSubmatch(content, -1) {
			typ, msgID, key := sub[1], sub[2], sub[3]
			id := "res|" + typ + "|" + msgID + "|" + key
			if seen[id] {
				continue
			}
			seen[id] = true
			name, _ := url.QueryUnescape(sub[4])
			name = strings.TrimSpace(name)
			f := ConvFile{URL: sub[0], ResType: typ, ResMsgID: msgID, ResKey: key, Name: name}
			if typ == ResTypeImage {
				f.Kind, f.Type = ConvFileImage, "image"
				if f.Name == "" {
					f.Name = "图片"
				}
			} else {
				f.Kind, f.Type = ConvFileFile, fileTypeByName(name)
				if f.Name == "" {
					f.Name = "文件"
				}
			}
			out = append(out, f)
		}
	}

	// 2. 飞书云文档链接（Markdown 链接文字作为名称兜底）
	texts := map[string]string{}
	for _, sub := range mdLinkRe.FindAllStringSubmatch(content, -1) {
		if norm, _, ok := NormalizeFeishuDocURL(sub[2]); ok {
			t := unescapeMDText(sub[1])
			if t != "" && !strings.HasPrefix(t, "http://") && !strings.HasPrefix(t, "https://") && texts[norm] == "" {
				texts[norm] = t
			}
		}
	}
	for _, cand := range urlCandRe.FindAllString(content, -1) {
		norm, typ, ok := NormalizeFeishuDocURL(cand)
		if !ok || seen["link|"+norm] {
			continue
		}
		seen["link|"+norm] = true
		out = append(out, ConvFile{Kind: ConvFileLink, Type: typ, URL: norm, Name: texts[norm]})
	}
	return out
}

// convFileKey 合并键：链接按规范化地址；附件按「资源类型 + 消息 + key」
func convFileKey(f ConvFile) string {
	if f.Kind == ConvFileLink {
		return "link|" + f.URL
	}
	return "res|" + f.ResType + "|" + f.ResMsgID + "|" + f.ResKey
}

// CollectConversationFiles 汇总会话全部消息里的文件与链接：同一条目合并（时间、发送人、定位消息取最近一次，名称取最近一次非空），
// 按时间倒序；时间相同按首次出现的先后倒序保持稳定。
func CollectConversationFiles(msgs []FileSourceMessage) []ConvFile {
	idx := map[string]int{}
	var out []ConvFile
	order := map[string]int{}
	seq := 0
	for _, m := range msgs {
		for _, f := range ExtractMessageFiles(m.Content) {
			k := convFileKey(f)
			seq++
			i, ok := idx[k]
			if !ok {
				f.MessageID, f.SenderName, f.SenderType, f.CreatedAt, f.Occurrences = m.ID, m.SenderName, m.SenderType, m.CreatedAt, 1
				idx[k] = len(out)
				order[k] = seq
				out = append(out, f)
				continue
			}
			cur := &out[i]
			cur.Occurrences++
			if !m.CreatedAt.Before(cur.CreatedAt) {
				cur.MessageID, cur.SenderName, cur.SenderType, cur.CreatedAt = m.ID, m.SenderName, m.SenderType, m.CreatedAt
				order[k] = seq
				if f.Name != "" {
					cur.Name = f.Name
				}
			} else if cur.Name == "" {
				cur.Name = f.Name
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.After(out[b].CreatedAt)
		}
		return order[convFileKey(out[a])] > order[convFileKey(out[b])]
	})
	return out
}
