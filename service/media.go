package service

import (
	"io"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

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
// 文件附件里的位图图片与 PDF 也按嗅探结果输出（供浏览器内联预览）；SVG 等可执行脚本的格式不在嗅探结果里，仍为 octet-stream。
func resourceContentType(typ string, data []byte) string {
	ct := http.DetectContentType(data)
	if strings.HasPrefix(ct, "image/") {
		return ct
	}
	if typ == feishu.ResTypeFile && ct == "application/pdf" {
		return ct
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
		now := time.Now()
		_ = os.Chtimes(cachePath, now, now) // 修改时间即「最近访问时间」，淘汰按它排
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
	} else {
		go pruneMediaCacheAsync(filepath.Dir(cachePath))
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

// ConversationFiles 会话「文件」页签：从本地已同步的消息里识别飞书云文档链接与附件（不访问飞书）。
// 附件地址改写为本会话的资源下载代理；会话不存在返回 ErrResourceNotFound。
func (s *WorkbenchService) ConversationFiles(convID string) ([]feishu.ConvFile, error) {
	if s.store.GetConversationByID(convID) == nil {
		return nil, ErrResourceNotFound
	}
	msgs := s.store.GetMessagesByConversationID(convID)
	src := make([]feishu.FileSourceMessage, 0, len(msgs))
	for _, m := range msgs {
		if m == nil {
			continue
		}
		id := m.ID
		if id == "" {
			id = m.FeishuMsgID
		}
		src = append(src, feishu.FileSourceMessage{ID: id, SenderName: m.SenderName, SenderType: m.SenderType, Content: m.Content, CreatedAt: m.CreatedAt})
	}
	files := feishu.CollectConversationFiles(src)
	for i := range files {
		f := &files[i]
		if f.Kind != feishu.ConvFileLink {
			name := ""
			if f.Kind == feishu.ConvFileFile {
				name = f.Name
			}
			f.URL = resourceURL(convID, f.ResType, f.ResMsgID, f.ResKey, name)
		}
	}
	if files == nil {
		files = []feishu.ConvFile{}
	}
	return files, nil
}

// 资源缓存上限：总大小 1GB，按最近访问时间（文件修改时间，命中时刷新）淘汰最久未用的；超过 30 天未访问的直接删除
const (
	mediaCacheMaxBytes = int64(1) << 30
	mediaCacheMaxAge   = 30 * 24 * time.Hour
)

var mediaPruneMu sync.Mutex

func pruneMediaCacheAsync(dir string) {
	if !mediaPruneMu.TryLock() {
		return // 已有清理在跑
	}
	defer mediaPruneMu.Unlock()
	if n, err := pruneMediaCache(dir, mediaCacheMaxBytes, mediaCacheMaxAge, time.Now()); err != nil {
		log.Printf("⚠️ 清理消息资源缓存失败: %v", err)
	} else if n > 0 {
		log.Printf("🧹 消息资源缓存淘汰 %d 个文件", n)
	}
}

// pruneMediaCache 清理缓存目录：先删超过 maxAge 未访问的，再按最近访问时间从旧到新删到总大小 ≤ maxBytes。
// 只处理目录下的普通文件（不含写入中的 .tmp-*）；返回删除的文件数。
func pruneMediaCache(dir string, maxBytes int64, maxAge time.Duration, now time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	type item struct {
		path string
		size int64
		at   time.Time
	}
	var items []item
	var total int64
	removed := 0
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if maxAge > 0 && now.Sub(info.ModTime()) > maxAge {
			if os.Remove(p) == nil {
				removed++
			}
			continue
		}
		items = append(items, item{p, info.Size(), info.ModTime()})
		total += info.Size()
	}
	if maxBytes > 0 && total > maxBytes {
		sort.Slice(items, func(a, b int) bool { return items[a].at.Before(items[b].at) })
		for _, it := range items {
			if total <= maxBytes {
				break
			}
			if os.Remove(it.path) == nil {
				total -= it.size
				removed++
			}
		}
	}
	return removed, nil
}

// GetExternalMediaResource 下载并缓存任意飞书 Drive/Bitable 附件媒体文件
func (s *WorkbenchService) GetExternalMediaResource(rawURL string) (*MessageResource, error) {
	sum := sha256.Sum256([]byte(rawURL))
	cacheKey := hex.EncodeToString(sum[:])
	cacheFile := filepath.Join(s.cfg.Server.DataDir, "media", "ext_" + cacheKey)

	// 1. 优先读本地磁盘缓存
	if data, err := os.ReadFile(cacheFile); err == nil && len(data) > 0 {
		return &MessageResource{
			Data:        data,
			ContentType: resourceContentType(feishu.ResTypeImage, data),
			Cached:      true,
		}, nil
	}

	// 2. 飞书 OpenAPI 下载，带当前租户/用户 Token
	token, err := s.client.GetEffectiveToken()
	if err != nil {
		return nil, fmt.Errorf("获取飞书访问令牌失败: %w", err)
	}

	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求飞书媒体链接失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("飞书媒体返回状态码: %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 30<<20)) // 30MB
	if err != nil {
		return nil, fmt.Errorf("读取媒体数据失败: %w", err)
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" || strings.HasPrefix(ct, "text/plain") {
		ct = resourceContentType(feishu.ResTypeImage, data)
	}

	// 异步落盘缓存
	_ = os.MkdirAll(filepath.Dir(cacheFile), 0755)
	_ = os.WriteFile(cacheFile, data, 0644)

	return &MessageResource{
		Data:        data,
		ContentType: ct,
		Cached:      false,
	}, nil
}
