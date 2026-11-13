package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ibpc-workbench/model"
)

type ProjectStore struct {
	mu       sync.RWMutex
	filePath string
	projects map[string]*model.Project
}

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
			Description: "默认主项目（面向百胜 iBPC 实施工程）",
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}
		ps.saveLocked()
	}
}

func (ps *ProjectStore) saveLocked() {
	list := make([]*model.Project, 0, len(ps.projects))
	for _, p := range ps.projects {
		list = append(list, p)
	}
	data, _ := json.MarshalIndent(list, "", "  ")
	_ = os.WriteFile(ps.filePath, data, 0644)
}

func (ps *ProjectStore) ListProjects() []*model.Project {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	list := make([]*model.Project, 0, len(ps.projects))
	for _, p := range ps.projects {
		cp := *p
		list = append(list, &cp)
	}
	return list
}

func (ps *ProjectStore) GetProject(id string) *model.Project {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if p, ok := ps.projects[id]; ok {
		cp := *p
		return &cp
	}
	return nil
}

func (ps *ProjectStore) SaveProject(p *model.Project) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if p.ID == "" {
		p.ID = fmt.Sprintf("proj_%d", time.Now().Unix())
		p.CreatedAt = time.Now()
	}
	p.UpdatedAt = time.Now()
	ps.projects[p.ID] = p
	ps.saveLocked()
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
	p.GlobalLinks = append(p.GlobalLinks, link)
	p.UpdatedAt = time.Now()
	ps.saveLocked()
	return nil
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
			p.GlobalLinks = append(p.GlobalLinks[:i], p.GlobalLinks[i+1:]...)
			p.UpdatedAt = time.Now()
			ps.saveLocked()
			return nil
		}
	}
	return nil
}
