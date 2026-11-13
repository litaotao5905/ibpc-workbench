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
