package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"ibpc-workbench/model"
)

var (
	ErrDevDocURL        = errors.New("请输入飞书新版文档的 HTTPS 链接（/docx/…）")
	ErrDevDocNotPrivate = errors.New("目标飞书文档须由你本人拥有、关闭链接分享且无其他协作者")
	ErrDevDocPermission = errors.New("飞书未授予文档所有者或分享权限读取能力，请联系应用管理员开通权限后重新授权")
	devDocTokenPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

func ParseDevDocURL(raw string) (token, canonical string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return "", "", ErrDevDocURL
	}
	host := strings.ToLower(u.Hostname())
	if host != "feishu.cn" && !strings.HasSuffix(host, ".feishu.cn") &&
		host != "larksuite.com" && !strings.HasSuffix(host, ".larksuite.com") {
		return "", "", ErrDevDocURL
	}
	token, found := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/docx/")
	if !found || !devDocTokenPattern.MatchString(token) {
		return "", "", ErrDevDocURL
	}
	return token, "https://" + host + "/docx/" + token, nil
}

type devDocData struct {
	Document struct {
		Revision int `json:"revision_id"`
	} `json:"document"`
	Block struct {
		ID       string   `json:"block_id"`
		Type     int      `json:"block_type"`
		Children []string `json:"children"`
	} `json:"block"`
	Revision int `json:"document_revision_id"`
}

func (s *DriveSecureService) ensurePrivateDevDoc(token, owner string) error {
	auth := s.client.GetUserAuth()
	if auth == nil {
		return ErrUserAuthRequired
	}
	if owner == "" || auth.OpenID != owner {
		return ErrDevDocNotPrivate
	}

	var metadata struct {
		Metas []struct {
			Token string `json:"doc_token"`
			Type  string `json:"doc_type"`
			Owner string `json:"owner_id"`
		} `json:"metas"`
	}
	body := map[string]any{"request_docs": []map[string]string{{"doc_token": token, "doc_type": "docx"}}}
	if err := s.devDocRequest(http.MethodPost, "/open-apis/drive/v1/metas/batch_query?user_id_type=open_id", body, &metadata); err != nil {
		return err
	}
	if len(metadata.Metas) != 1 || metadata.Metas[0].Token != token || metadata.Metas[0].Type != "docx" || metadata.Metas[0].Owner != owner {
		return ErrDevDocNotPrivate
	}

	var settings struct {
		Public struct {
			LinkShare string `json:"link_share_entity"`
		} `json:"permission_public"`
	}
	if err := s.devDocRequest(http.MethodGet, "/open-apis/drive/v2/permissions/"+token+"/public?type=docx", nil, &settings); err != nil {
		return err
	}
	if settings.Public.LinkShare != "closed" {
		return ErrDevDocNotPrivate
	}

	var members struct {
		Items *[]struct {
			ID   string `json:"member_id"`
			Type string `json:"member_type"`
		} `json:"items"`
		HasMore bool `json:"has_more"`
	}
	if err := s.devDocRequest(http.MethodGet, "/open-apis/drive/v1/permissions/"+token+"/members?type=docx", nil, &members); err != nil {
		return err
	}
	if members.Items == nil || members.HasMore {
		return ErrDevDocNotPrivate
	}
	for _, member := range *members.Items {
		if member.ID != owner || member.Type != "openid" {
			return ErrDevDocNotPrivate
		}
	}
	return nil
}

// UpdateDevEnvDoc replaces the body of a dedicated private document at its current
// revision. It inserts the replacement before removing the previous credentials.
func (s *DriveSecureService) UpdateDevEnvDoc(token, docURL, owner string, dev *model.DeveloperProfile) (*SecureDocResult, error) {
	if !devDocTokenPattern.MatchString(token) {
		return nil, ErrDevDocURL
	}
	content := buildDocContent(dev)
	result := &SecureDocResult{DocToken: token, DocURL: docURL, Summary: secureDocSummary, ContentHash: contentHash(content)}
	snap := s.cfg.Snapshot()
	if snap.Server.Mock || snap.Feishu.AppID == "" {
		return result, nil
	}
	if err := s.ensurePrivateDevDoc(token, owner); err != nil {
		return nil, err
	}
	path := "/open-apis/docx/v1/documents/" + token
	var doc devDocData
	if err := s.devDocRequest(http.MethodGet, path, nil, &doc); err != nil {
		return nil, err
	}
	if doc.Document.Revision <= 0 {
		return nil, errors.New("飞书未返回目标文档版本")
	}

	rootPath := path + "/blocks/" + token
	query := fmt.Sprintf("?document_revision_id=%d", doc.Document.Revision)
	var root devDocData
	if err := s.devDocRequest(http.MethodGet, rootPath+query, nil, &root); err != nil {
		return nil, err
	}
	if root.Block.ID != token || root.Block.Type != 1 {
		return nil, errors.New("飞书未返回目标文档正文")
	}
	var inserted devDocData
	children := rootPath + "/children"
	blocks := devDocTextBlocks(content)
	body := map[string]any{"index": 0, "children": blocks}
	if err := s.devDocRequest(http.MethodPost, children+query, body, &inserted); err != nil {
		return nil, err
	}
	// Empty children: insert alone finishes the update (no batch_delete).
	// Non-empty: delete only the previous body after the newly inserted blocks.
	if len(root.Block.Children) == 0 {
		return result, nil
	}
	if inserted.Revision <= doc.Document.Revision {
		return nil, errors.New("新内容已写入，无法确认版本，请检查文档并重试更新")
	}
	body = map[string]any{
		"start_index": len(blocks),
		"end_index":   len(blocks) + len(root.Block.Children),
	}
	delPath := fmt.Sprintf("%s/batch_delete?document_revision_id=%d", children, inserted.Revision)
	if err := s.devDocRequest(http.MethodDelete, delPath, body, nil); err != nil {
		// Revision conflicts (concurrent edits) surface here; caller can retry the update.
		return nil, fmt.Errorf("新内容已写入，但旧正文尚未移除，请重试更新：%w", err)
	}
	return result, nil
}

func devDocTextBlocks(content string) []map[string]any {
	// Feishu caps a text block at 100,000 UTF-16 code units.
	const maxRunes = 48_000
	runes := []rune(strings.ReplaceAll(content, "\r\n", "\n"))
	var blocks []map[string]any
	for len(runes) > 0 {
		n := min(len(runes), maxRunes)
		blocks = append(blocks, map[string]any{
			"block_type": 2,
			"text": map[string]any{
				"elements": []any{map[string]any{"text_run": map[string]string{"content": string(runes[:n])}}},
			},
		})
		runes = runes[n:]
	}
	return blocks
}

// Feishu error details for document operations may contain portions of the text
// being written. Keep them out of HTTP responses and application logs.
func (s *DriveSecureService) devDocRequest(method, path string, body, dest any) error {
	data, err := s.client.DoUserRequest(method, path, body)
	if err != nil {
		if errors.Is(err, ErrUserAuthRequired) || errors.Is(err, ErrUserAuthExpired) {
			return err
		}
		var remote *apiError
		if errors.As(err, &remote) {
			return devDocRemoteError(remote.HTTPStatus, remote.Code)
		}
		return errors.New("飞书文档接口暂不可用，请重试")
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Code == nil {
		return errors.New("飞书文档接口响应无效")
	}
	if *envelope.Code != 0 {
		return devDocRemoteError(0, *envelope.Code)
	}
	if dest != nil && (len(envelope.Data) == 0 || json.Unmarshal(envelope.Data, dest) != nil) {
		return errors.New("飞书文档接口响应缺少必要信息")
	}
	return nil
}

func devDocRemoteError(status, code int) error {
	switch {
	case status == http.StatusUnauthorized:
		return ErrUserAuthExpired
	case status == http.StatusForbidden || code == 99991672 || code == 99991679:
		if status > 0 {
			return fmt.Errorf("%w（HTTP %d，飞书错误码 %d）", ErrDevDocPermission, status, code)
		}
		return fmt.Errorf("%w（飞书错误码 %d）", ErrDevDocPermission, code)
	case status == http.StatusNotFound:
		return fmt.Errorf("飞书未找到目标文档（HTTP 404，错误码 %d），请确认文档是否已被删除或链接有误", code)
	case status == http.StatusTooManyRequests:
		return errors.New("飞书文档接口请求过于频繁（HTTP 429），请稍后重试")
	case status >= http.StatusInternalServerError:
		return fmt.Errorf("飞书文档服务暂时不可用（HTTP %d），请稍后重试", status)
	case status > 0:
		return fmt.Errorf("飞书文档操作失败（HTTP %d，错误码 %d），请核对文档是否存在及操作权限", status, code)
	default:
		return fmt.Errorf("飞书文档操作失败（错误码 %d），请核对文档是否存在及操作权限", code)
	}
}
