package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ibpc-workbench/feishu"
)

type WorkspaceDirectory struct {
	OpenID string
	Source string
	Space  string
	Parent string
	Page   string
}

type WorkspacePage struct {
	Nodes     []feishu.WSNode `json:"nodes"`
	Next      string          `json:"next_page,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type workspaceCacheEntry struct {
	Directory WorkspaceDirectory `json:"directory"`
	Page      WorkspacePage      `json:"page"`
}

const workspaceCacheMaxAge = 24 * time.Hour

type WorkspaceCacheStore struct {
	mu    sync.RWMutex
	path  string
	pages map[WorkspaceDirectory]WorkspacePage
}

func NewWorkspaceCacheStore(dir string) (*WorkspaceCacheStore, error) {
	s := &WorkspaceCacheStore{path: filepath.Join(dir, "workspace_tree.json"), pages: make(map[WorkspaceDirectory]WorkspacePage)}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var entries []workspaceCacheEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return s, err
	}
	for _, entry := range entries {
		if time.Since(entry.Page.UpdatedAt) <= workspaceCacheMaxAge {
			s.pages[entry.Directory] = entry.Page
		}
	}
	return s, nil
}

func (s *WorkspaceCacheStore) Get(key WorkspaceDirectory) (WorkspacePage, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	page, ok := s.pages[key]
	if !ok || time.Since(page.UpdatedAt) > workspaceCacheMaxAge {
		return WorkspacePage{}, false
	}
	page.Nodes = append([]feishu.WSNode{}, page.Nodes...)
	return page, true
}

func (s *WorkspaceCacheStore) Put(key WorkspaceDirectory, page WorkspacePage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	page.Nodes = append([]feishu.WSNode{}, page.Nodes...)
	s.pages[key] = page
	return s.save()
}

func (s *WorkspaceCacheStore) Remove(key WorkspaceDirectory) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pages[key]; !ok {
		return nil
	}
	delete(s.pages, key)
	return s.save()
}

func (s *WorkspaceCacheStore) save() error {
	entries := make([]workspaceCacheEntry, 0, len(s.pages))
	for key, page := range s.pages {
		if time.Since(page.UpdatedAt) > workspaceCacheMaxAge {
			delete(s.pages, key)
			continue
		}
		entries = append(entries, workspaceCacheEntry{key, page})
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, data, 0o600)
}
