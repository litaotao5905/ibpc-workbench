package service

import (
	"fmt"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// ListProjects 获取全部项目
func (s *WorkbenchService) ListProjects() []*model.Project {
	return s.projectStore.ListProjects()
}

// GetProject 获取单个项目详情
func (s *WorkbenchService) GetProject(id string) *model.Project {
	if id == "" {
		id = "default"
	}
	return s.projectStore.GetProject(id)
}

// SaveProject 新增或修改项目
func (s *WorkbenchService) SaveProject(actor Actor, p *model.Project) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return fmt.Errorf("项目名称不能为空")
	}
	return s.projectStore.SaveProject(p)
}

// AddProjectGlobalLink 添加项目级全局默认工作区关联
func (s *WorkbenchService) AddProjectGlobalLink(actor Actor, projectID string, link model.WorkspaceLink) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	if projectID == "" {
		projectID = "default"
	}
	link.ID = fmt.Sprintf("gl_%d", time.Now().UnixNano())
	link.IsGlobal = true
	link.AddedAt = time.Now()
	return s.projectStore.AddGlobalLink(projectID, link)
}

// RemoveProjectGlobalLink 移除项目级全局默认工作区关联
func (s *WorkbenchService) RemoveProjectGlobalLink(actor Actor, projectID, linkID string) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	if projectID == "" {
		projectID = "default"
	}
	return s.projectStore.RemoveGlobalLink(projectID, linkID)
}

// GetMergedWorkspaceLinks 获取当前范围的合并工作区列表：全局默认项（IsGlobal=true） + 个人添加项
func (s *WorkbenchService) GetMergedWorkspaceLinks(actor Actor, projectID, scope string) ([]model.WorkspaceLink, error) {
	if actor.OpenID == "" {
		return nil, ErrNoActor
	}
	if scope != "" && scope != "global" {
		if err := s.validWorkspaceScope(scope); err != nil {
			return nil, err
		}
	}
	personal := s.store.GetWorkspaceLinks(actor.OpenID, scope)

	// 获取项目全局配置项
	if projectID == "" {
		projectID = "default"
	}
	proj := s.projectStore.GetProject(projectID)
	var globals []model.WorkspaceLink
	if proj != nil {
		for _, gl := range proj.GlobalLinks {
			g := gl
			g.IsGlobal = true
			globals = append(globals, g)
		}
	}

	// 合并返回：全局项置前，个人项在后
	merged := make([]model.WorkspaceLink, 0, len(globals)+len(personal))
	merged = append(merged, globals...)
	merged = append(merged, personal...)
	return merged, nil
}
