package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

const workspaceSyncInterval = 15 * time.Minute
const workspaceActiveWindow = time.Hour

type workspaceLoad struct {
	done chan struct{}
	page storage.WorkspacePage
	err  error
}

type workspaceLoadError struct {
	err error
	at  time.Time
}

type workspaceSync struct {
	mu       sync.Mutex
	pending  map[storage.WorkspaceDirectory]*workspaceLoad
	failures map[storage.WorkspaceDirectory]workspaceLoadError
	visited  map[storage.WorkspaceDirectory]time.Time
}

// BrowseCachedWorkspace returns the current page, or indicates a background load is pending.
// Legacy synchronous refreshes may wait for the result; the browser polls instead.
func (s *WorkbenchService) BrowseCachedWorkspace(ctx context.Context, actor Actor, source, space, parent, page string, refresh, wait bool) (storage.WorkspacePage, bool, error) {
	cached, load, err := s.requestWorkspacePage(actor, source, space, parent, page, refresh)
	if load == nil {
		return cached, false, err
	}
	if !wait {
		return storage.WorkspacePage{}, true, nil
	}
	select {
	case <-load.done:
		return load.page, false, load.err
	case <-ctx.Done():
		return storage.WorkspacePage{}, false, ctx.Err()
	}
}

func (s *WorkbenchService) requestWorkspacePage(actor Actor, source, space, parent, page string, refresh bool) (storage.WorkspacePage, *workspaceLoad, error) {
	if actor.OpenID == "" {
		return storage.WorkspacePage{}, nil, ErrNoActor
	}
	if source != "drive" && source != "wiki" {
		return storage.WorkspacePage{}, nil, fmt.Errorf("来源无效")
	}
	if s.cfg.Snapshot().Server.Mock {
		return storage.WorkspacePage{Nodes: mockBrowse(source, space, parent), UpdatedAt: time.Now()}, nil, nil
	}
	if s.personalAuth(actor.OpenID) == nil {
		return storage.WorkspacePage{}, nil, feishu.ErrUserAuthRequired
	}
	key := storage.WorkspaceDirectory{OpenID: actor.OpenID, Source: source, Space: space, Parent: parent, Page: page}
	syncState := &s.workspaceSync
	syncState.mu.Lock()
	defer syncState.mu.Unlock()
	syncState.visited[key] = time.Now()
	if running := syncState.pending[key]; running != nil {
		return storage.WorkspacePage{}, running, nil
	}

	if !refresh {
		// A poll after a refresh must see that refresh's error before an older cached page.
		if last := syncState.failures[key]; time.Since(last.at) < time.Minute {
			return storage.WorkspacePage{}, nil, last.err
		}
		if cached, ok := s.workspaceCache.Get(key); ok {
			return cached, nil, nil
		}
	}
	return storage.WorkspacePage{}, s.startWorkspaceLoadLocked(key), nil
}

func (s *WorkbenchService) startWorkspaceLoad(key storage.WorkspaceDirectory) *workspaceLoad {
	s.workspaceSync.mu.Lock()
	defer s.workspaceSync.mu.Unlock()
	if running := s.workspaceSync.pending[key]; running != nil {
		return running
	}
	return s.startWorkspaceLoadLocked(key)
}

// Caller holds workspaceSync.mu and has checked that the directory is not already loading.
func (s *WorkbenchService) startWorkspaceLoadLocked(key storage.WorkspaceDirectory) *workspaceLoad {
	syncState := &s.workspaceSync
	load := &workspaceLoad{done: make(chan struct{})}
	syncState.pending[key] = load
	go func() {
		queuedAt := time.Now()
		var startedAt time.Time
		s.WithActor(key.OpenID, func() {
			startedAt = time.Now()
			if s.client.GetUserAuth() == nil {
				load.err = feishu.ErrUserAuthRequired
				return
			}
			actor := Actor{OpenID: key.OpenID}
			load.page.Nodes, load.page.Next, load.err = s.BrowseWorkspace(actor, key.Source, key.Space, key.Parent, key.Page)
		})
		if elapsed := time.Since(queuedAt); elapsed > 5*time.Second {
			log.Printf("工作区目录加载耗时：来源=%s，身份锁排队=%s，飞书请求=%s", key.Source, startedAt.Sub(queuedAt).Round(time.Millisecond), time.Since(startedAt).Round(time.Millisecond))
		}
		if load.err == nil {
			load.page.UpdatedAt = time.Now()
			if err := s.workspaceCache.Put(key, load.page); err != nil {
				log.Printf("工作区目录缓存保存失败: %v", err)
			}
		} else if errors.Is(load.err, feishu.ErrUserAuthRequired) || errors.Is(load.err, feishu.ErrUserAuthExpired) ||
			errors.Is(load.err, feishu.ErrDrivePermission) || feishu.IsPermissionError(load.err) {
			if err := s.workspaceCache.Remove(key); err != nil {
				log.Printf("工作区目录缓存清理失败: %v", err)
			}
		}
		syncState.mu.Lock()
		delete(syncState.pending, key)
		if load.err != nil {
			syncState.failures[key] = workspaceLoadError{load.err, time.Now()}
		} else {
			delete(syncState.failures, key)
		}
		close(load.done)
		syncState.mu.Unlock()
	}()
	return load
}

func workspaceLinkDirectory(openID string, link model.WorkspaceLink) (storage.WorkspaceDirectory, bool) {
	key := storage.WorkspaceDirectory{OpenID: openID, Source: link.Source}
	switch {
	case link.Source == "drive" && link.Kind == "folder" && link.Token != "":
		key.Parent = link.Token
	case link.Source == "wiki" && link.Kind == "space" && link.SpaceID != "":
		key.Space = link.SpaceID
	case link.Source == "wiki" && link.Kind == "node" && link.SpaceID != "" && link.Token != "":
		key.Space, key.Parent = link.SpaceID, link.Token
	default:
		return key, false
	}
	return key, true
}

func (s *WorkbenchService) StartWorkspaceSyncLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(workspaceSyncInterval)
		defer ticker.Stop()
		for {
			if !s.cfg.Snapshot().Server.Mock {
				s.syncWorkspaceCache(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *WorkbenchService) syncWorkspaceCache(ctx context.Context) {
	for _, project := range s.ListProjects() {
		if ctx.Err() != nil {
			return
		}
		ws, _, err := s.ProjectService(project.ID)
		if err != nil {
			log.Printf("加载项目工作区缓存失败: %s: %v", project.ID, err)
			continue
		}
		ws.warmWorkspace(ctx)
	}
}

func (s *WorkbenchService) warmWorkspace(ctx context.Context) {
	dirs := make(map[storage.WorkspaceDirectory]bool)
	users := make(map[string]bool)
	project := s.GetProject(s.projectID)
	for _, auth := range s.accountStore.ListUserAuths() {
		openID := auth.OpenID
		if openID == "" {
			openID = model.SeedAdminOpenID
		}
		if CanAccessProject(project, s.accountStore.UserByOpenID(openID)) {
			users[openID] = true
		}
	}
	s.workspaceSync.mu.Lock()
	for key, at := range s.workspaceSync.visited {
		if users[key.OpenID] && time.Since(at) <= workspaceActiveWindow {
			dirs[key] = true
		} else {
			delete(s.workspaceSync.visited, key)
		}
	}
	for key, fail := range s.workspaceSync.failures {
		if time.Since(fail.at) > workspaceSyncInterval {
			delete(s.workspaceSync.failures, key)
		}
	}
	s.workspaceSync.mu.Unlock()

	convs := s.store.GetRawConversations()
	for openID := range users {
		addDirectories := func(links []model.WorkspaceLink) {
			for _, link := range links {
				if key, ok := workspaceLinkDirectory(openID, link); ok {
					dirs[key] = true
				}
			}
		}
		addDirectories(project.GlobalLinks)
		addDirectories(s.store.GetWorkspaceLinks(openID, "project"))
		for _, conv := range convs {
			if conv.Status == "closed" || time.Since(conv.LastMessageAt) > workspaceActiveWindow {
				continue
			}
			scopes := []string{"conv:" + conv.ID}
			for _, it := range conv.SourceItems {
				scopes = append(scopes, "item:"+it.ListID+":"+it.RecordID)
			}
			for _, scope := range scopes {
				addDirectories(s.store.GetWorkspaceLinks(openID, scope))
			}
		}
	}
	queue := make([]storage.WorkspaceDirectory, 0, len(dirs))
	for key := range dirs {
		queue = append(queue, key)
	}
	enqueue := func(key storage.WorkspaceDirectory) {
		if !dirs[key] {
			dirs[key] = true
			queue = append(queue, key)
		}
	}
	// Give directly linked and recently opened directories priority over descendants.
	const maxRemoteReads = 100
	remoteReads := 0
	for i := 0; i < len(queue) && ctx.Err() == nil; i++ {
		key := queue[i]
		page, ok := s.workspaceCache.Get(key)
		if !ok || time.Since(page.UpdatedAt) >= workspaceSyncInterval {
			if remoteReads >= maxRemoteReads {
				continue
			}
			remoteReads++
			load := s.startWorkspaceLoad(key)
			select {
			case <-ctx.Done():
				return
			case <-load.done:
			}
			if load.err != nil {
				continue
			}
			page = load.page
		}
		if page.Next != "" && page.Next != key.Page && (key.Parent != "" || key.Space != "") {
			next := key
			next.Page = page.Next
			enqueue(next)
		}
		if key.Parent == "" && key.Space == "" {
			continue
		}
		for _, node := range page.Nodes {
			if !node.Expandable {
				continue
			}
			if child, ok := workspaceLinkDirectory(key.OpenID, model.WorkspaceLink{
				Source: node.Source, Kind: node.Kind, Token: node.Token, SpaceID: node.SpaceID,
			}); ok {
				enqueue(child)
			}
		}
	}
}
