package feishu

import (
	"encoding/json"
	"errors"
	"net/http"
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
	titleTTL             = 15 * time.Minute
	titleMissTTL         = 2 * time.Minute
	titleRetryTTL        = 15 * time.Second
	wikiTitleConcurrency = 4
)

func lookupLinkTitle(openID string, link FeishuLink) (titleEntry, bool) {
	titleMu.Lock()
	defer titleMu.Unlock()
	entry, ok := titleCache[openID+"|"+link.Kind+"|"+link.Token]
	return entry, ok && time.Now().Before(entry.until)
}

// CachedLinkTitle returns an unexpired title from the actor's in-memory cache.
func CachedLinkTitle(openID, rawURL string) string {
	if openID == "" {
		return ""
	}
	link, ok := ParseFeishuLink(rawURL)
	if ok {
		if entry, hit := lookupLinkTitle(openID, link); hit {
			return entry.title
		}
	}
	return ""
}

func linkTitleMissTTL(code int, err error) time.Duration {
	var response *apiError
	if errors.As(err, &response) {
		if response.HTTPStatus == http.StatusForbidden || response.HTTPStatus == http.StatusNotFound {
			return titleMissTTL
		}
		code = response.Code
	}
	switch code {
	case 131006, 1061004, 99991679: // Wiki permission, Drive permission, missing scope.
		return titleMissTTL
	case 0:
		if err == nil {
			return titleMissTTL
		}
	}
	return titleRetryTTL
}

func (s *IMService) wikiLinkTitle(token string) (string, time.Duration) {
	b, err := s.client.DoUserRequest("GET", "/open-apis/wiki/v2/spaces/get_node?token="+url.QueryEscape(token), nil)
	var r struct {
		Code int `json:"code"`
		Data struct {
			Node struct {
				Title string `json:"title"`
			} `json:"node"`
		} `json:"data"`
	}
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err == nil && r.Code == 0 && r.Data.Node.Title != "" {
		return r.Data.Node.Title, titleTTL
	}
	return "", linkTitleMissTTL(r.Code, err)
}

// ResolveLinkTitles 批量取链接标题，返回 原链接 → 标题（取不到的不在结果里）。
func (s *IMService) ResolveLinkTitles(openID string, urls []string) map[string]string {
	out := map[string]string{}
	type lookup struct {
		urls  []string
		title string
		ttl   time.Duration
	}
	pending := map[FeishuLink]*lookup{}
	for _, raw := range urls {
		link, ok := ParseFeishuLink(raw)
		if !ok {
			continue
		}
		if entry, hit := lookupLinkTitle(openID, link); hit {
			if entry.title != "" {
				out[raw] = entry.title
			}
			continue
		}
		if pending[link] == nil {
			pending[link] = &lookup{}
		}
		pending[link].urls = append(pending[link].urls, raw)
	}
	var wiki sync.WaitGroup
	limit := make(chan struct{}, wikiTitleConcurrency)
	var docs []map[string]string
	for link, result := range pending {
		if link.Kind == "wiki" {
			wiki.Add(1)
			go func(token string, result *lookup) {
				defer wiki.Done()
				limit <- struct{}{}
				defer func() { <-limit }()
				result.title, result.ttl = s.wikiLinkTitle(token)
			}(link.Token, result)
		} else {
			docs = append(docs, map[string]string{"doc_token": link.Token, "doc_type": link.Kind})
		}
	}
	if len(docs) > 0 {
		b, err := s.client.DoUserRequest("POST", "/open-apis/drive/v1/metas/batch_query", map[string]interface{}{"request_docs": docs, "with_url": false})
		var r struct {
			Code int `json:"code"`
			Data struct {
				Metas []struct {
					DocToken string `json:"doc_token"`
					DocType  string `json:"doc_type"`
					Title    string `json:"title"`
				} `json:"metas"`
				FailedList []struct {
					Token string `json:"token"`
					Code  int    `json:"code"`
				} `json:"failed_list"`
			} `json:"data"`
		}
		if err == nil {
			err = json.Unmarshal(b, &r)
		}
		failed := make(map[string]int, len(r.Data.FailedList))
		for _, entry := range r.Data.FailedList {
			failed[entry.Token] = entry.Code
		}
		for link, result := range pending {
			if link.Kind != "wiki" {
				code := r.Code
				if err == nil && code == 0 {
					code = failed[link.Token]
				}
				result.ttl = linkTitleMissTTL(code, err)
			}
		}
		if err == nil && r.Code == 0 {
			for _, meta := range r.Data.Metas {
				if result := pending[FeishuLink{Kind: meta.DocType, Token: meta.DocToken}]; result != nil && meta.DocType != "wiki" && meta.Title != "" {
					result.title, result.ttl = meta.Title, titleTTL
				}
			}
		}
	}
	wiki.Wait()
	for link, result := range pending {
		key := openID + "|" + link.Kind + "|" + link.Token
		titleMu.Lock()
		// An overlapping successful lookup takes precedence over a miss.
		entry, hit := titleCache[key]
		if result.title != "" || !hit || entry.title == "" || !time.Now().Before(entry.until) {
			entry = titleEntry{result.title, time.Now().Add(result.ttl)}
			titleCache[key] = entry
		}
		titleMu.Unlock()
		if entry.title != "" {
			for _, raw := range result.urls {
				out[raw] = entry.title
			}
		}
	}
	return out
}
