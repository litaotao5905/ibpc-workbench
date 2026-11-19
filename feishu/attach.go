package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// 飞书上传限制：IM 图片 ≤10MB，云盘文件 upload_all ≤20MB（不能为空）
const (
	MaxUploadImageBytes = 10 << 20
	MaxUploadFileBytes  = 20 << 20

	// DriveCacheFolderName 每人云盘根目录下的附件缓存文件夹名（不自动清理）
	DriveCacheFolderName = "呆呆鸟附件缓存"

	// ProjectCacheRootFolderName 应用云空间下按项目归档的公共缓存根目录名
	ProjectCacheRootFolderName = "AI开发工作台-项目缓存"
)

// ErrUploadTooLarge 附件超过飞书大小限制
var ErrUploadTooLarge = fmt.Errorf("附件超过飞书大小限制")

// ErrDrivePermission 令牌缺少云盘 / 图片上传权限（需在开放平台开通并重新授权）
var ErrDrivePermission = errors.New("飞书授权缺少云盘或图片上传权限")

// IsImageUpload 按文件名扩展名判断是否按图片发送（飞书图片接口支持的格式）
func IsImageUpload(filename string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".tiff", ".ico", ".heic":
		return true
	}
	return false
}

// permissionHint 把飞书「无权限 / scope 缺失」类错误翻译成可操作的提示
func permissionHint(code int, msg string) error {
	switch code {
	case 99991672, 99991679, 99991676, 1061004, 1061002, 230027, 234001:
		return fmt.Errorf("%w（code=%d）：请在飞书开放平台为应用开通云盘/图片相关权限后，重新做个人授权", ErrDrivePermission, code)
	}
	if strings.Contains(msg, "scope") || strings.Contains(msg, "permission") {
		return fmt.Errorf("%w（code=%d: %s）", ErrDrivePermission, code, msg)
	}
	return nil
}

type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func parseEnvelope(b []byte, what string) (json.RawMessage, error) {
	var e apiEnvelope
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("%s：解析响应失败: %w", what, err)
	}
	if e.Code != 0 {
		if pe := permissionHint(e.Code, e.Msg); pe != nil {
			return nil, fmt.Errorf("%s：%w", what, pe)
		}
		return nil, fmt.Errorf("%s失败 [code=%d]: %s", what, e.Code, e.Msg)
	}
	return e.Data, nil
}

// UploadIMImage 上传图片到 IM，返回 image_key
func (s *IMService) UploadIMImage(filename string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("文件内容为空")
	}
	if len(data) > MaxUploadImageBytes {
		return "", fmt.Errorf("%w：图片不能超过 10MB", ErrUploadTooLarge)
	}
	b, err := s.client.DoUserMultipart("/open-apis/im/v1/images", map[string]string{"image_type": "message"}, "image", filepath.Base(filename), data)
	if err != nil {
		return "", fmt.Errorf("上传图片失败: %w", err)
	}
	raw, err := parseEnvelope(b, "上传图片")
	if err != nil {
		return "", err
	}
	var d struct {
		ImageKey string `json:"image_key"`
	}
	if json.Unmarshal(raw, &d) != nil || d.ImageKey == "" {
		return "", fmt.Errorf("上传图片失败：响应缺少 image_key")
	}
	return d.ImageKey, nil
}

// CreateDriveFolder 在云盘根目录创建文件夹，返回 token
func (s *IMService) CreateDriveFolder(name string) (string, error) {
	b, err := s.client.DoUserRequest("POST", "/open-apis/drive/v1/files/create_folder", map[string]string{"name": name, "folder_token": ""})
	if err != nil {
		return "", fmt.Errorf("创建云盘文件夹失败: %w", err)
	}
	raw, err := parseEnvelope(b, "创建云盘文件夹")
	if err != nil {
		return "", err
	}
	var d struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Token == "" {
		return "", fmt.Errorf("创建云盘文件夹失败：响应缺少 token")
	}
	return d.Token, nil
}

// UploadDriveFile 上传文件到云盘指定文件夹（≤20MB 走 upload_all），返回 file_token
func (s *IMService) UploadDriveFile(folderToken, filename string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("文件内容为空")
	}
	if len(data) > MaxUploadFileBytes {
		return "", fmt.Errorf("%w：文件不能超过 20MB", ErrUploadTooLarge)
	}
	filename = filepath.Base(filename)
	fields := map[string]string{
		"file_name":   filename,
		"parent_type": "explorer",
		"parent_node": folderToken,
		"size":        strconv.Itoa(len(data)),
	}
	b, err := s.client.DoUserMultipart("/open-apis/drive/v1/files/upload_all", fields, "file", filename, data)
	if err != nil {
		return "", fmt.Errorf("上传文件到云盘失败: %w", err)
	}
	raw, err := parseEnvelope(b, "上传文件到云盘")
	if err != nil {
		return "", err
	}
	var d struct {
		FileToken string `json:"file_token"`
	}
	if json.Unmarshal(raw, &d) != nil || d.FileToken == "" {
		return "", fmt.Errorf("上传文件到云盘失败：响应缺少 file_token")
	}
	return d.FileToken, nil
}

// DriveFileURL 取云盘文件的访问链接
func (s *IMService) DriveFileURL(fileToken string) (string, error) {
	b, err := s.client.DoUserRequest("POST", "/open-apis/drive/v1/metas/batch_query", map[string]interface{}{
		"request_docs": []map[string]string{{"doc_token": fileToken, "doc_type": "file"}},
		"with_url":     true,
	})
	if err != nil {
		return "", fmt.Errorf("获取文件链接失败: %w", err)
	}
	raw, err := parseEnvelope(b, "获取文件链接")
	if err != nil {
		return "", err
	}
	var d struct {
		Metas []struct {
			URL string `json:"url"`
		} `json:"metas"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Metas) == 0 || d.Metas[0].URL == "" {
		return "", fmt.Errorf("获取文件链接失败：响应缺少 url")
	}
	return d.Metas[0].URL, nil
}

// PostItem post 消息里的一段：文字 / 图片 / 链接，各占一个段落
type PostItem struct {
	Text     string // 文字段落（与 ImageKey、LinkURL 三选一）
	ImageKey string
	LinkText string
	LinkURL  string
}

// SendThreadPost 以话题回复的方式发一条 post（富文本）消息，返回消息 ID
func (s *IMService) SendThreadPost(rootMessageID string, items []PostItem) (string, error) {
	if rootMessageID == "" {
		return "", fmt.Errorf("root_message_id 不能为空")
	}
	var paras [][]map[string]string
	for _, it := range items {
		switch {
		case it.ImageKey != "":
			paras = append(paras, []map[string]string{{"tag": "img", "image_key": it.ImageKey}})
		case it.LinkURL != "":
			paras = append(paras, []map[string]string{{"tag": "a", "text": it.LinkText, "href": it.LinkURL}})
		case it.Text != "":
			paras = append(paras, []map[string]string{{"tag": "text", "text": it.Text}})
		}
	}
	if len(paras) == 0 {
		return "", fmt.Errorf("消息内容为空")
	}
	cb, _ := json.Marshal(map[string]interface{}{"zh_cn": map[string]interface{}{"title": "", "content": paras}})
	body := map[string]interface{}{"msg_type": "post", "content": string(cb), "reply_in_thread": true}
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s/reply", url.PathEscape(rootMessageID))
	respBytes, err := s.client.DoUserRequest("POST", path, body)
	if err != nil {
		return "", fmt.Errorf("在话题中回复消息失败: %w", err)
	}
	var resp sendMsgResp
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return "", fmt.Errorf("解析回复响应失败: %w", err)
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("回复飞书话题失败 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return resp.Data.MessageID, nil
}

// ImageEchoMarkdown 本地回显用：图片占位（绑定到实际发出的消息 ID）
func ImageEchoMarkdown(msgID, key string) string {
	return bindResourceMsgID(imageMarkdown(key), msgID)
}

// UploadBitableAttachment uploads media into the base that will receive the record.
func (b *BitableService) UploadBitableAttachment(appToken, filename string, data []byte, image bool) (string, error) {
	parentType := "bitable_file"
	if image {
		parentType = "bitable_image"
	}
	filename = filepath.Base(filename)
	fields := map[string]string{
		"file_name": filename, "parent_type": parentType, "parent_node": appToken, "size": strconv.Itoa(len(data)),
	}
	raw, err := b.client.DoUserMultipart("/open-apis/drive/v1/medias/upload_all", fields, "file", filename, data)
	if err != nil {
		return "", err
	}
	dataJSON, err := parseEnvelope(raw, "上传多维表格附件")
	if err != nil {
		return "", err
	}
	var result struct {
		FileToken string `json:"file_token"`
	}
	if json.Unmarshal(dataJSON, &result) != nil || result.FileToken == "" {
		return "", fmt.Errorf("上传多维表格附件失败：响应缺少 file_token")
	}
	return result.FileToken, nil
}

func wrapTenantDriveErr(what string, err error) error {
	if err == nil {
		return nil
	}
	var ae *apiError
	if errors.As(err, &ae) {
		if pe := permissionHint(ae.Code, ae.Msg); pe != nil {
			return fmt.Errorf("%s：%w", what, pe)
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// GetAppDriveRootFolderToken 获取应用自己云空间的根目录 folder_token（tenant_access_token）。
func (s *IMService) GetAppDriveRootFolderToken() (string, error) {
	b, err := s.client.DoTenantRequest("GET", "/open-apis/drive/explorer/v2/root_folder/meta", nil)
	if err != nil {
		return "", wrapTenantDriveErr("获取应用云盘根目录失败", err)
	}
	raw, err := parseEnvelope(b, "获取应用云盘根目录")
	if err != nil {
		return "", err
	}
	var d struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || strings.TrimSpace(d.Token) == "" {
		return "", fmt.Errorf("获取应用云盘根目录失败：响应缺少 token")
	}
	return strings.TrimSpace(d.Token), nil
}

// FindAppDriveFolderByName 在应用云空间指定父目录下按名称查找文件夹（避免重复创建同名文件夹）。
func (s *IMService) FindAppDriveFolderByName(parentToken, name string) (token, folderURL string, found bool, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", false, nil
	}
	pageToken := ""
	for page := 0; page < 10; page++ {
		q := url.Values{}
		q.Set("page_size", "200")
		if strings.TrimSpace(parentToken) != "" {
			q.Set("folder_token", strings.TrimSpace(parentToken))
		}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		b, reqErr := s.client.DoTenantRequest("GET", "/open-apis/drive/v1/files?"+q.Encode(), nil)
		if reqErr != nil {
			return "", "", false, wrapTenantDriveErr("列举应用云盘目录失败", reqErr)
		}
		raw, envErr := parseEnvelope(b, "列举应用云盘目录")
		if envErr != nil {
			return "", "", false, envErr
		}
		var d struct {
			Files []struct {
				Token string `json:"token"`
				Name  string `json:"name"`
				Type  string `json:"type"`
				URL   string `json:"url"`
			} `json:"files"`
			HasMore   bool   `json:"has_more"`
			PageToken string `json:"page_token"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return "", "", false, fmt.Errorf("解析应用云盘目录失败: %w", err)
		}
		for _, f := range d.Files {
			if f.Type == "folder" && strings.TrimSpace(f.Name) == name && strings.TrimSpace(f.Token) != "" {
				u := strings.TrimSpace(f.URL)
				if u == "" {
					u, _ = s.AppDriveMetaURL(f.Token, "folder")
				}
				return strings.TrimSpace(f.Token), u, true, nil
			}
		}
		if !d.HasMore || d.PageToken == "" {
			break
		}
		pageToken = d.PageToken
	}
	return "", "", false, nil
}

// CreateAppDriveFolder 在应用云空间创建子文件夹（parentToken 可为空表示根目录）。
func (s *IMService) CreateAppDriveFolder(parentToken, name string) (token, folderURL string, err error) {
	b, reqErr := s.client.DoTenantRequest("POST", "/open-apis/drive/v1/files/create_folder", map[string]string{
		"name":         name,
		"folder_token": strings.TrimSpace(parentToken),
	})
	if reqErr != nil {
		return "", "", wrapTenantDriveErr("创建应用云盘文件夹失败", reqErr)
	}
	raw, envErr := parseEnvelope(b, "创建应用云盘文件夹")
	if envErr != nil {
		return "", "", envErr
	}
	var d struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if json.Unmarshal(raw, &d) != nil || strings.TrimSpace(d.Token) == "" {
		return "", "", fmt.Errorf("创建应用云盘文件夹失败：响应缺少 token")
	}
	tok := strings.TrimSpace(d.Token)
	u := strings.TrimSpace(d.URL)
	if u == "" {
		u, _ = s.AppDriveMetaURL(tok, "folder")
	}
	return tok, u, nil
}

// EnsureAppDriveFolder 先按名查找，找不到再在应用云空间创建同名文件夹。
func (s *IMService) EnsureAppDriveFolder(parentToken, name string) (token, folderURL string, err error) {
	if tok, u, found, fErr := s.FindAppDriveFolderByName(parentToken, name); fErr != nil {
		return "", "", fErr
	} else if found {
		return tok, u, nil
	}
	return s.CreateAppDriveFolder(parentToken, name)
}

func (s *IMService) grantAppDriveFolderMemberView(folderToken, memberType, memberID string) error {
	folderToken = strings.TrimSpace(folderToken)
	memberID = strings.TrimSpace(memberID)
	if folderToken == "" || memberID == "" {
		return nil
	}
	path := "/open-apis/drive/v1/permissions/" + url.PathEscape(folderToken) + "/members?type=folder&need_notification=false"
	b, err := s.client.DoTenantRequest("POST", path, map[string]string{
		"member_type": memberType,
		"member_id":   memberID,
		"perm":        "view",
	})
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && (ae.Code == 1063003 || strings.Contains(strings.ToLower(ae.Msg), "exist")) {
			return nil
		}
		return wrapTenantDriveErr("授权项目缓存目录访问失败", err)
	}
	var env apiEnvelope
	if jsonErr := json.Unmarshal(b, &env); jsonErr == nil && env.Code != 0 {
		if env.Code == 1063003 || strings.Contains(strings.ToLower(env.Msg), "exist") {
			return nil
		}
		if pe := permissionHint(env.Code, env.Msg); pe != nil {
			return fmt.Errorf("授权项目缓存目录访问：%w", pe)
		}
		return fmt.Errorf("授权项目缓存目录访问失败 [code=%d]: %s", env.Code, env.Msg)
	}
	return nil
}

// GrantAppDriveFolderChatView 为项目协同飞书群授予应用缓存文件夹的可阅读权限（openchat / view）。
func (s *IMService) GrantAppDriveFolderChatView(folderToken, chatID string) error {
	return s.grantAppDriveFolderMemberView(folderToken, "openchat", chatID)
}

// GrantAppDriveFolderUserView 为指定成员（openid）授予应用缓存文件夹的可阅读权限（项目未配协同群时兜底）。
func (s *IMService) GrantAppDriveFolderUserView(folderToken, openID string) error {
	return s.grantAppDriveFolderMemberView(folderToken, "openid", openID)
}

// UploadAppDriveFile 以应用身份把文件传到指定应用云空间目录（≤20MB），返回 file_token。
func (s *IMService) UploadAppDriveFile(folderToken, filename string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("文件内容为空")
	}
	if len(data) > MaxUploadFileBytes {
		return "", fmt.Errorf("%w：文件不能超过 20MB", ErrUploadTooLarge)
	}
	filename = filepath.Base(filename)
	fields := map[string]string{
		"file_name":   filename,
		"parent_type": "explorer",
		"parent_node": strings.TrimSpace(folderToken),
		"size":        strconv.Itoa(len(data)),
	}
	b, err := s.client.DoTenantMultipart("/open-apis/drive/v1/files/upload_all", fields, "file", filename, data)
	if err != nil {
		return "", wrapTenantDriveErr("上传文件到项目云盘缓存失败", err)
	}
	raw, err := parseEnvelope(b, "上传文件到项目云盘缓存")
	if err != nil {
		return "", err
	}
	var d struct {
		FileToken string `json:"file_token"`
	}
	if json.Unmarshal(raw, &d) != nil || d.FileToken == "" {
		return "", fmt.Errorf("上传文件到项目云盘缓存失败：响应缺少 file_token")
	}
	return d.FileToken, nil
}

// AppDriveMetaURL 以应用身份查询文件或文件夹的飞书原生访问链接。
func (s *IMService) AppDriveMetaURL(token, docType string) (string, error) {
	b, err := s.client.DoTenantRequest("POST", "/open-apis/drive/v1/metas/batch_query", map[string]interface{}{
		"request_docs": []map[string]string{{"doc_token": strings.TrimSpace(token), "doc_type": docType}},
		"with_url":     true,
	})
	if err != nil {
		return "", wrapTenantDriveErr("获取云盘链接失败", err)
	}
	raw, err := parseEnvelope(b, "获取云盘链接")
	if err != nil {
		return "", err
	}
	var d struct {
		Metas []struct {
			URL string `json:"url"`
		} `json:"metas"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Metas) == 0 || d.Metas[0].URL == "" {
		return "", fmt.Errorf("获取云盘链接失败：响应缺少 url")
	}
	return d.Metas[0].URL, nil
}
