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
	"regexp"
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
func (s *WorkbenchService) resourceURL(convID, typ, msgID, key, name string) string {
	u := "/api/conversations/" + url.PathEscape(convID) + "/messages/" + url.PathEscape(msgID) +
		"/resources/" + url.PathEscape(key) + "?type=" + url.QueryEscape(typ)
	if name != "" {
		u += "&name=" + url.QueryEscape(name)
	}
	if s.projectID != "" {
		u += "&project_id=" + url.QueryEscape(s.projectID)
	}
	return u
}

// withResourceURLs 把消息内容中的资源占位引用（feishu-res://…）改写为本会话的资源代理地址（就地修改传入的副本）
func (s *WorkbenchService) withResourceURLs(convID string, msgs []*model.Message) []*model.Message {
	for _, m := range msgs {
		if m == nil || !strings.Contains(m.Content, "feishu-res://") {
			continue
		}
		m.Content = feishu.RewriteResourceRefs(m.Content, func(typ, msgID, key, name string) string {
			return s.resourceURL(convID, typ, msgID, key, name)
		})
	}
	return msgs
}

// mediaCachePath keeps cached attachments under the identity that downloaded them.
func mediaCachePath(dataDir, openID, msgID, key, typ string) string {
	sum := sha256.Sum256([]byte(openID + "\x00" + msgID + "\x00" + key + "\x00" + typ))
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

// GetMessageResource 资源代理：校验消息属于该会话且消息内容引用了该资源后，优先无锁读本地磁盘缓存；
// 仅在缓存未命中时才获取 actorMu 并以本人身份从飞书下载缓存，避免被后台全表同步堵塞缩略图。
func (s *WorkbenchService) GetMessageResource(openID, convID, msgID, key, typ string) (*MessageResource, error) {
	return s.getMessageResource(openID, convID, msgID, key, typ, true)
}

// getMessageResourceLocked 供已持有 actorMu 的服务内部逻辑调用（禁止重入 WithActor）。
func (s *WorkbenchService) getMessageResourceLocked(openID, convID, msgID, key, typ string) (*MessageResource, error) {
	return s.getMessageResource(openID, convID, msgID, key, typ, false)
}

func (s *WorkbenchService) validateMessageResource(convID, msgID, key, typ string) error {
	if typ != feishu.ResTypeImage && typ != feishu.ResTypeFile {
		return ErrResourceBadRequest
	}
	if !feishu.ValidResourceID(msgID) || !feishu.ValidResourceID(key) {
		return ErrResourceBadRequest
	}
	if s.store.GetConversationByID(convID) == nil {
		return ErrResourceNotFound
	}
	for _, m := range s.store.GetMessagesByConversationID(convID) {
		if m != nil && m.FeishuMsgID == msgID && feishu.ContentHasResource(m.Content, typ, msgID, key) {
			return nil
		}
	}
	return ErrResourceNotFound
}

func (s *WorkbenchService) getMessageResource(openID, convID, msgID, key, typ string, lockOnMiss bool) (*MessageResource, error) {
	if err := s.validateMessageResource(convID, msgID, key, typ); err != nil {
		return nil, err
	}

	dataDir := s.cfg.Snapshot().Server.DataDir
	cachePath := mediaCachePath(dataDir, openID, msgID, key, typ)
	if data := readMediaCache(cachePath); len(data) > 0 {
		return &MessageResource{Data: data, ContentType: resourceContentType(typ, data), Cached: true}, nil
	}

	var (
		data   []byte
		cached bool
		err    error
	)
	dl := func() {
		if hit := readMediaCache(cachePath); len(hit) > 0 {
			data = hit
			cached = true
			return
		}
		if s.client.GetUserAuth() == nil {
			err = feishu.ErrUserAuthRequired
			return
		}
		if s.downloadResource == nil {
			err = fmt.Errorf("资源下载未初始化")
			return
		}
		data, _, err = s.downloadResource(msgID, key, typ)
	}
	if lockOnMiss {
		s.WithActor(openID, dl)
	} else {
		dl()
	}
	if err != nil {
		return nil, err
	}
	if cached {
		return &MessageResource{Data: data, ContentType: resourceContentType(typ, data), Cached: true}, nil
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("飞书返回的资源为空")
	}
	cacheMedia(cachePath, data)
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
	return s.ConversationFilesForActor("", convID)
}

func (s *WorkbenchService) ConversationFilesForActor(openID, convID string) ([]feishu.ConvFile, error) {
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
		if f.Kind == feishu.ConvFileLink {
			if f.Name == "" {
				f.Name = feishu.CachedLinkTitle(openID, f.URL)
			}
		} else {
			name := ""
			if f.Kind == feishu.ConvFileFile {
				name = f.Name
			}
			f.URL = s.resourceURL(convID, f.ResType, f.ResMsgID, f.ResKey, name)
		}
	}
	if files == nil {
		files = []feishu.ConvFile{}
	}
	return files, nil
}

// 资源缓存上限：总大小 500 MiB，按最近访问时间（文件修改时间，命中时刷新）淘汰最久未用的；超过 30 天未访问的直接删除
const (
	mediaCacheMaxBytes = 500 << 20
	mediaCacheMaxAge   = 30 * 24 * time.Hour
)

var mediaPruneMu sync.Mutex

func readMediaCache(path string) []byte {
	mediaPruneMu.Lock()
	defer mediaPruneMu.Unlock()
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 30<<20 {
		return nil
	}
	now := time.Now()
	if now.Sub(info.ModTime()) > mediaCacheMaxAge {
		_ = os.Remove(path)
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	_ = os.Chtimes(path, now, now)
	return data
}

func cleanupMediaCache(dataDir string) {
	mediaPruneMu.Lock()
	defer mediaPruneMu.Unlock()
	pruneMediaDirectory(filepath.Join(dataDir, "media"))
}

func cacheMedia(path string, data []byte) {
	mediaPruneMu.Lock()
	defer mediaPruneMu.Unlock()
	if int64(len(data)) > mediaCacheMaxBytes {
		return
	}
	if err := writeMediaCache(path, data); err != nil {
		log.Printf("写入媒体缓存失败: %v", err)
		return
	}
	pruneMediaDirectory(filepath.Dir(path))
}

func pruneMediaDirectory(dir string) {
	if _, err := pruneMediaCache(dir, mediaCacheMaxBytes, mediaCacheMaxAge, time.Now()); err != nil {
		log.Printf("清理媒体缓存失败: %v", err)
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

// Only file and media downloads are proxied. Other authenticated Feishu APIs keep their own handlers.
var mediaDownloadPath = regexp.MustCompile(`^/open-apis/drive/v1/(files|medias)/[a-zA-Z0-9_-]+/download$`)

func (s *WorkbenchService) GetExternalMediaResource(openID, rawURL string) (*MessageResource, error) {
	target, err := url.Parse(rawURL)
	if err != nil || target.Scheme != "https" || target.Host != "open.feishu.cn" || target.User != nil ||
		!mediaDownloadPath.MatchString(target.Path) || target.EscapedPath() != target.Path {
		return nil, ErrResourceBadRequest
	}

	snap := s.cfg.Snapshot()
	if snap.Server.Mock {
		return nil, ErrResourceNotFound
	}
	sum := sha256.Sum256([]byte(openID + "\x00" + rawURL))
	cacheFile := filepath.Join(snap.Server.DataDir, "media", "ext_"+hex.EncodeToString(sum[:]))
	if data := readMediaCache(cacheFile); len(data) > 0 {
		return &MessageResource{Data: data, ContentType: resourceContentType(feishu.ResTypeFile, data), Cached: true}, nil
	}
	var (
		data   []byte
		cached bool
		dlErr  error
	)
	s.WithActor(openID, func() {
		if hit := readMediaCache(cacheFile); len(hit) > 0 {
			data = hit
			cached = true
			return
		}
		if s.client.GetUserAuth() == nil {
			dlErr = feishu.ErrUserAuthRequired
			return
		}
		data, _, dlErr = s.client.DoUserRequestRaw(http.MethodGet, target.RequestURI(), 30<<20)
	})
	if dlErr != nil {
		return nil, dlErr
	}
	if cached {
		return &MessageResource{Data: data, ContentType: resourceContentType(feishu.ResTypeFile, data), Cached: true}, nil
	}
	if len(data) == 0 {
		return nil, ErrResourceNotFound
	}
	cacheMedia(cacheFile, data)
	return &MessageResource{Data: data, ContentType: resourceContentType(feishu.ResTypeFile, data)}, nil
}
