package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"ibpc-workbench/model"
)

type ProjectStore struct {
	mu       sync.RWMutex
	filePath string
	projects map[string]*model.Project
}

var ErrProjectChanged = errors.New("项目已更新，请刷新后重试")

func NewProjectStore(dataDir string) *ProjectStore {
	ps := &ProjectStore{
		filePath: filepath.Join(dataDir, "projects.json"),
		projects: make(map[string]*model.Project),
	}
	ps.load()
	return ps
}

func (ps *ProjectStore) load() {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	data, err := os.ReadFile(ps.filePath)
	if err == nil {
		var list []*model.Project
		if json.Unmarshal(data, &list) == nil {
			for _, p := range list {
				if p != nil && p.ID != "" {
					ps.projects[p.ID] = p
				}
			}
		}
	}

	// 保证默认项目存在（平滑兼容当前 iBPC）
	if _, ok := ps.projects["default"]; !ok {
		ps.projects["default"] = &model.Project{
			ID:          "default",
			Name:        "百胜 iBPC",
			Description: "面向百胜 iBPC 实施工程",
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}
		if err := ps.saveLocked(); err != nil {
			log.Printf("保存默认项目失败：%v", err)
		}
	}
}

func (ps *ProjectStore) saveLocked() error {
	list := make([]*model.Project, 0, len(ps.projects))
	for _, p := range ps.projects {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writeFileAtomic(ps.filePath, data, 0o600)
}

func cloneProject(p *model.Project) *model.Project {
	cp := *p
	cp.CommChats = slices.Clone(p.CommChats)
	cp.GlobalLinks = slices.Clone(p.GlobalLinks)
	cp.BackgroundFiles = slices.Clone(p.BackgroundFiles)
	cp.MemberIDs = slices.Clone(p.MemberIDs)
	cp.MemberRoles = maps.Clone(p.MemberRoles)
	cp.AdminIDs = slices.Clone(p.AdminIDs)
	cp.InsightMemberIDs = slices.Clone(p.InsightMemberIDs)
	if p.BitableSettings != nil {
		settings := *p.BitableSettings
		settings.Fields = maps.Clone(settings.Fields)
		cp.BitableSettings = &settings
	}
	return &cp
}

func (ps *ProjectStore) ListProjects() []*model.Project {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	list := make([]*model.Project, 0, len(ps.projects))
	for _, p := range ps.projects {
		list = append(list, cloneProject(p))
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ID == "default" || list[j].ID == "default" {
			return list[i].ID == "default"
		}
		return list[i].Name < list[j].Name || (list[i].Name == list[j].Name && list[i].ID < list[j].ID)
	})
	return list
}

func (ps *ProjectStore) GetProject(id string) *model.Project {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if p, ok := ps.projects[id]; ok {
		return cloneProject(p)
	}
	return nil
}

type ProjectBackgroundEdit struct {
	Add    []model.ProjectBackground
	Remove []string
}

const (
	MaxProjectBackgroundFiles = 5
	MaxProjectBackgroundBytes = 20 << 20
)

func (ps *ProjectStore) SaveProject(p *model.Project) error {
	return ps.SaveProjectWithBackground(p, ProjectBackgroundEdit{})
}

func (ps *ProjectStore) SaveProjectWithBackground(p *model.Project, edit ProjectBackgroundEdit) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := time.Now()
	if p.ID == "" {
		p.ID = fmt.Sprintf("proj_%d", now.UnixNano())
		for ps.projects[p.ID] != nil {
			now = now.Add(time.Nanosecond)
			p.ID = fmt.Sprintf("proj_%d", now.UnixNano())
		}
		p.CreatedAt = now
	}
	prior := ps.projects[p.ID]
	// Full-project writes based on a loaded project must not restore stale membership or grants.
	if prior != nil && !p.UpdatedAt.IsZero() && !p.UpdatedAt.Equal(prior.UpdatedAt) {
		return ErrProjectChanged
	}
	p.BackgroundFiles = nil
	if prior != nil {
		p.CreatedAt = prior.CreatedAt
		p.GlobalLinks = slices.Clone(prior.GlobalLinks)
		p.DriveCacheFolderToken = prior.DriveCacheFolderToken
		p.DriveCacheFolderURL = prior.DriveCacheFolderURL
		for _, file := range prior.BackgroundFiles {
			if !slices.Contains(edit.Remove, file.ID) {
				p.BackgroundFiles = append(p.BackgroundFiles, file)
			}
		}
	}
	p.BackgroundFiles = append(p.BackgroundFiles, edit.Add...)
	var bytes int64
	for _, file := range p.BackgroundFiles {
		bytes += file.Size
	}
	if len(p.BackgroundFiles) > MaxProjectBackgroundFiles || bytes > MaxProjectBackgroundBytes {
		return fmt.Errorf("项目背景最多 5 份文件，合计不超过 20 MB")
	}
	p.UpdatedAt = now
	return ps.commitLocked(p.ID, cloneProject(p))
}

func (ps *ProjectStore) commitLocked(id string, next *model.Project) error {
	prior := ps.projects[id]
	ps.projects[id] = next
	if err := ps.saveLocked(); err != nil {
		if prior != nil {
			ps.projects[id] = prior
		} else {
			delete(ps.projects, id)
		}
		return err
	}
	return nil
}

func (ps *ProjectStore) AddGlobalLink(projectID string, link model.WorkspaceLink) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.projects[projectID]
	if !ok {
		return fmt.Errorf("项目不存在")
	}
	for _, l := range p.GlobalLinks {
		if l.Source == link.Source && l.Token == link.Token && l.SpaceID == link.SpaceID {
			return nil // 已存在
		}
	}
	next := cloneProject(p)
	next.GlobalLinks = append(next.GlobalLinks, link)
	next.UpdatedAt = time.Now()
	return ps.commitLocked(projectID, next)
}

func (ps *ProjectStore) RemoveGlobalLink(projectID, linkID string) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.projects[projectID]
	if !ok {
		return fmt.Errorf("项目不存在")
	}
	for i, l := range p.GlobalLinks {
		if l.ID == linkID {
			next := cloneProject(p)
			next.GlobalLinks = slices.Delete(next.GlobalLinks, i, i+1)
			next.UpdatedAt = time.Now()
			return ps.commitLocked(projectID, next)
		}
	}
	return nil
}

// SetProjectDriveCacheFolder saves the project's shared Feishu Drive cache folder token & URL.
func (ps *ProjectStore) SetProjectDriveCacheFolder(projectID, token, folderURL string) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.projects[projectID]
	if !ok {
		return fmt.Errorf("项目不存在")
	}
	next := cloneProject(p)
	next.DriveCacheFolderToken = token
	next.DriveCacheFolderURL = folderURL
	next.UpdatedAt = time.Now()
	return ps.commitLocked(projectID, next)
}
