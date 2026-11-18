package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// PersistedViewerCache 按 (open_id, list_id) 隔离落盘的个人飞书视图缓存，
// 确保服务重启后各自用户仍可读回自己此前已校验通过的数据，同时绝不跨用户共享。
type PersistedViewerCache struct {
	OpenID string           `json:"open_id"`
	ListID string           `json:"list_id"`
	Source string           `json:"source"`
	Auth   [32]byte         `json:"auth"`
	Until  time.Time        `json:"until"`
	Cache  *model.ListCache `json:"cache"`
}

func (s *Store) viewerCacheDir() string {
	return filepath.Join(filepath.Dir(s.filePath), "viewer_cache")
}

func viewerCacheFileName(openID, listID string) string {
	sum := sha256.Sum256([]byte(openID + "\x00" + listID))
	return hex.EncodeToString(sum[:]) + ".json"
}

// LoadViewerCache 读取指定用户的个人视图缓存；不存在或校验不匹配返回 nil, nil。
func (s *Store) LoadViewerCache(openID, listID string) (*PersistedViewerCache, error) {
	openID = strings.TrimSpace(openID)
	listID = strings.TrimSpace(listID)
	if openID == "" || listID == "" {
		return nil, nil
	}
	path := filepath.Join(s.viewerCacheDir(), viewerCacheFileName(openID, listID))
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out PersistedViewerCache
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.OpenID != openID || out.ListID != listID || out.Cache == nil {
		return nil, nil
	}
	return &out, nil
}

// SaveViewerCache 原子落盘单个用户的完整已校验视图缓存（权限 0600）。
func (s *Store) SaveViewerCache(openID, listID string, entry PersistedViewerCache) error {
	openID = strings.TrimSpace(openID)
	listID = strings.TrimSpace(listID)
	if openID == "" || listID == "" || entry.Cache == nil {
		return nil
	}
	entry.OpenID = openID
	entry.ListID = listID
	dir := s.viewerCacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vc-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, filepath.Join(dir, viewerCacheFileName(openID, listID)))
}

// DeleteViewerCache 清除指定用户/清单的个人持久化缓存（任一参数为空表示通配）。
func (s *Store) DeleteViewerCache(openID, listID string) error {
	openID = strings.TrimSpace(openID)
	listID = strings.TrimSpace(listID)
	dir := s.viewerCacheDir()
	if openID != "" && listID != "" {
		err := os.Remove(filepath.Join(dir, viewerCacheFileName(openID, listID)))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, de.Name())
		if openID == "" && listID == "" {
			_ = os.Remove(p)
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var meta struct {
			OpenID string `json:"open_id"`
			ListID string `json:"list_id"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		if (openID == "" || meta.OpenID == openID) && (listID == "" || meta.ListID == listID) {
			_ = os.Remove(p)
		}
	}
	return nil
}
