package feishu

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

// FeishuLink 解析出的飞书链接：kind 为云文档类型（docx/doc/sheet/bitable/file/slides/mindnote/folder）或 wiki
type FeishuLink struct {
	Kind  string
	Token string
}

var linkPathKinds = map[string]string{
	"docx": "docx", "docs": "doc", "doc": "doc", "sheets": "sheet", "base": "bitable",
	"file": "file", "slides": "slides", "mindnote": "mindnote", "wiki": "wiki",
}

// ParseFeishuLink 识别飞书域名下的文档 / 表格 / 多维表格 / 知识库 / 云盘文件 / 文件夹链接
func ParseFeishuLink(raw string) (FeishuLink, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return FeishuLink{}, false
	}
	h := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(h, ".feishu.cn") || strings.HasSuffix(h, ".larkoffice.com") || strings.HasSuffix(h, ".larksuite.com")) {
		return FeishuLink{}, false
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(seg) >= 3 && seg[0] == "drive" && seg[1] == "folder" && validLinkToken(seg[2]) {
		return FeishuLink{Kind: "folder", Token: seg[2]}, true
	}
	if len(seg) >= 2 {
		if k, ok := linkPathKinds[seg[0]]; ok && validLinkToken(seg[1]) {
			return FeishuLink{Kind: k, Token: seg[1]}, true
		}
	}
	return FeishuLink{}, false
}

// ValidLinkToken 飞书 token 格式校验
func ValidLinkToken(t string) bool { return validLinkToken(t) }

func validLinkToken(t string) bool {
	if len(t) < 8 || len(t) > 64 {
		return false
	}
	for _, c := range t {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

type titleEntry struct {
	title string
	until time.Time
}

// 标题按「发起人 + 类型 + token」缓存：标题是用该人的身份查的，不能给没有权限的人看。
var (
	titleMu    sync.Mutex
	titleCache = map[string]titleEntry{}
)

const (
	titleTTL    = 15 * time.Minute
	titleMissTL = 2 * time.Minute
)

// ResolveLinkTitles 批量取链接标题，返回 原链接 → 标题（取不到的不在结果里）。
func (s *IMService) ResolveLinkTitles(openID string, urls []string) map[string]string {
	out := map[string]string{}
	type item struct {
		raw string
		l   FeishuLink
	}
	var todo []item
	for _, raw := range urls {
		l, ok := ParseFeishuLink(raw)
		if !ok {
			continue
		}
		key := openID + "|" + l.Kind + "|" + l.Token
		titleMu.Lock()
		e, hit := titleCache[key]
		titleMu.Unlock()
		if hit && time.Now().Before(e.until) {
			if e.title != "" {
				out[raw] = e.title
			}
			continue
		}
		todo = append(todo, item{raw, l})
	}
	// 云文档类一次批量查；知识库逐个查
	var docs []map[string]string
	seen := map[string]bool{}
	for _, it := range todo {
		if it.l.Kind == "wiki" {
			continue
		}
		k := it.l.Kind + "|" + it.l.Token
		if !seen[k] {
			seen[k] = true
			docs = append(docs, map[string]string{"doc_token": it.l.Token, "doc_type": it.l.Kind})
		}
	}
	found := map[string]string{} // kind|token → title
	if len(docs) > 0 {
		b, err := s.client.DoUserRequest("POST", "/open-apis/drive/v1/metas/batch_query", map[string]interface{}{"request_docs": docs, "with_url": false})
		if err == nil {
			var r struct {
				Code int `json:"code"`
				Data struct {
					Metas []struct {
						DocToken string `json:"doc_token"`
						DocType  string `json:"doc_type"`
						Title    string `json:"title"`
					} `json:"metas"`
				} `json:"data"`
			}
			if json.Unmarshal(b, &r) == nil && r.Code == 0 {
				for _, m := range r.Data.Metas {
					found[m.DocType+"|"+m.DocToken] = m.Title
				}
			}
		}
	}
	for _, it := range todo {
		title := ""
		if it.l.Kind == "wiki" {
			if b, err := s.client.DoUserRequest("GET", "/open-apis/wiki/v2/spaces/get_node?token="+url.QueryEscape(it.l.Token), nil); err == nil {
				var r struct {
					Code int `json:"code"`
					Data struct {
						Node struct {
							Title string `json:"title"`
						} `json:"node"`
					} `json:"data"`
				}
				if json.Unmarshal(b, &r) == nil && r.Code == 0 {
					title = r.Data.Node.Title
				}
			}
		} else {
			title = found[it.l.Kind+"|"+it.l.Token]
		}
		ttl := titleTTL
		if title == "" {
			ttl = titleMissTL
		} else {
			out[it.raw] = title
		}
		titleMu.Lock()
		titleCache[openID+"|"+it.l.Kind+"|"+it.l.Token] = titleEntry{title, time.Now().Add(ttl)}
		titleMu.Unlock()
	}
	return out
}
