package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// ErrResourceNotFound 资源不属于该会话（会话不存在、消息不在该会话、或消息内容未引用该资源）
var ErrResourceNotFound = errors.New("资源不存在或不属于该会话")

// ErrResourceBadRequest 资源请求参数非法
var ErrResourceBadRequest = errors.New("资源请求参数非法")

// MessageResource 资源代理返回的内容
type MessageResource struct {
	Data        []byte
	ContentType string
	Cached      bool
}

// resourceURL 会话内消息资源的本地代理地址
func resourceURL(convID, typ, msgID, key, name string) string {
	u := "/api/conversations/" + url.PathEscape(convID) + "/messages/" + url.PathEscape(msgID) +
		"/resources/" + url.PathEscape(key) + "?type=" + url.QueryEscape(typ)
	if name != "" {
		u += "&name=" + url.QueryEscape(name)
	}
	return u
}

// withResourceURLs 把消息内容中的资源占位引用（feishu-res://…）改写为本会话的资源代理地址（就地修改传入的副本）
func withResourceURLs(convID string, msgs []*model.Message) []*model.Message {
	for _, m := range msgs {
		if m == nil || !strings.Contains(m.Content, "feishu-res://") {
			continue
		}
		m.Content = feishu.RewriteResourceRefs(m.Content, func(typ, msgID, key, name string) string {
			return resourceURL(convID, typ, msgID, key, name)
		})
	}
	return msgs
}

// mediaCachePath 资源磁盘缓存路径：<data_dir>/media/sha256(msgID|key|type)
func mediaCachePath(dataDir, msgID, key, typ string) string {
	sum := sha256.Sum256([]byte(msgID + "\x00" + key + "\x00" + typ))
	return filepath.Join(dataDir, "media", hex.EncodeToString(sum[:]))
}

// resourceContentType 实际返回的 Content-Type：图片只接受内容嗅探为 image/* 的数据（防止把 HTML 等当图片同源输出），
// 其余一律 application/octet-stream
func resourceContentType(typ string, data []byte) string {
	if typ == feishu.ResTypeImage {
		ct := http.DetectContentType(data)
		if strings.HasPrefix(ct, "image/") {
			return ct
		}
	}
	return "application/octet-stream"
}

// GetMessageResource 资源代理：校验消息属于该会话且消息内容引用了该资源后，优先读本地磁盘缓存，未命中再以本人身份从飞书下载并缓存
func (s *WorkbenchService) GetMessageResource(convID, msgID, key, typ string) (*MessageResource, error) {
	if typ != feishu.ResTypeImage && typ != feishu.ResTypeFile {
		return nil, ErrResourceBadRequest
	}
	if !feishu.ValidResourceID(msgID) || !feishu.ValidResourceID(key) {
		return nil, ErrResourceBadRequest
	}
	if s.store.GetConversationByID(convID) == nil {
		return nil, ErrResourceNotFound
	}
	owned := false
	for _, m := range s.store.GetMessagesByConversationID(convID) {
		if m != nil && m.FeishuMsgID == msgID && feishu.ContentHasResource(m.Content, typ, msgID, key) {
			owned = true
			break
		}
	}
	if !owned {
		return nil, ErrResourceNotFound
	}

	dataDir := s.cfg.Snapshot().Server.DataDir
	cachePath := mediaCachePath(dataDir, msgID, key, typ)
	if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
		return &MessageResource{Data: data, ContentType: resourceContentType(typ, data), Cached: true}, nil
	}

	if s.downloadResource == nil {
		return nil, fmt.Errorf("资源下载未初始化")
	}
	data, _, err := s.downloadResource(msgID, key, typ)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("飞书返回的资源为空")
	}
	if err := writeMediaCache(cachePath, data); err != nil {
		log.Printf("⚠️ 写入消息资源缓存失败（不影响本次返回）: %v", err)
	}
	return &MessageResource{Data: data, ContentType: resourceContentType(typ, data)}, nil
}

// writeMediaCache 原子写入缓存文件：目录 0700、文件 0600
func writeMediaCache(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
