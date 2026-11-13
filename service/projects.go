package service

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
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
	return s.saveProject(p)
}

// CanAccessProject preserves access to the original project for all existing accounts.
func CanAccessProject(p *model.Project, user *model.WorkbenchUser) bool {
	return p != nil && user != nil && (p.ID == "default" || user.Role == model.RoleAdmin ||
		slices.Contains(p.MemberIDs, user.OpenID) || slices.Contains(p.AdminIDs, user.OpenID))
}

func CanManageProject(p *model.Project, user *model.WorkbenchUser) bool {
	return p != nil && user != nil && (user.Role == model.RoleAdmin || (p.ID != "default" && slices.Contains(p.AdminIDs, user.OpenID)))
}

func (s *WorkbenchService) ProjectService(id string) (*WorkbenchService, *config.AppConfig, error) {
	if id == "" || id == "default" {
		return s, s.cfg, nil
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if ws := s.projectServices[id]; ws != nil {
		return ws, ws.cfg, nil
	}
	p := s.GetProject(id)
	if p == nil {
		return nil, nil, fmt.Errorf("项目不存在")
	}
	dir := filepath.Join(s.cfg.Snapshot().Server.DataDir, "projects", p.ID)
	store, err := storage.NewStore(dir)
	if err != nil {
		return nil, nil, err
	}
	cfg := config.NewProjectConfig(s.cfg, dir, p.GroupChatID, p.GroupName, projectBitable(p))
	ws := newWorkbenchService(cfg, store, s.accountStore, s.projectStore, p.ID, s.client, s.actorMu)
	ws.rootService = s
	if s.projectServices == nil {
		s.projectServices = make(map[string]*WorkbenchService)
	}
	s.projectServices[id] = ws
	return ws, cfg, nil
}

func projectBitable(p *model.Project) config.BitableConfig {
	value := config.BitableConfig{Enabled: true, AppToken: p.AppToken, TableID: p.TableID}
	if p.BitableSettings != nil {
		value.Enabled, value.ViewID = p.BitableSettings.Enabled, p.BitableSettings.ViewID
		m := p.BitableSettings.Fields
		value.FieldMapping = config.FieldMapping{
			Code: m["code"], Title: m["title"], Description: m["description"], Status: m["status"],
			Priority: m["priority"], Deadline: m["deadline"], Assignee: m["assignee"],
			Module: m["module"], Parent: m["parent"], Sort: m["sort"],
		}
	}
	return value
}

func projectSettings(b config.BitableConfig) *model.ProjectBitableSettings {
	f := b.FieldMapping
	return &model.ProjectBitableSettings{
		Enabled: b.Enabled, ViewID: b.ViewID,
		Fields: map[string]string{"code": f.Code, "title": f.Title, "description": f.Description, "status": f.Status,
			"priority": f.Priority, "deadline": f.Deadline, "assignee": f.Assignee, "module": f.Module, "parent": f.Parent, "sort": f.Sort},
	}
}

func (s *WorkbenchService) SaveProjectSettings(req config.SafeConfigForWeb) error {
	if s.rootService == nil {
		f := &req.Bitable.FieldMapping
		if f.Code == "" {
			f.Code = "-"
		}
		if f.Sort == "" {
			f.Sort = "-"
		}
		if err := s.cfg.UpdateFromWeb(req); err != nil {
			return err
		}
		s.invalidateProjectSync()
		if err := s.ensureDevelopmentList(); err != nil {
			log.Printf("刷新默认项目开发数据源登记失败：%v", err)
		}
		return nil
	}
	p := s.GetProject(s.projectID)
	if p == nil {
		return fmt.Errorf("项目不存在")
	}
	p.GroupChatID, p.GroupName = req.Feishu.GroupChatID, req.Feishu.GroupName
	p.AppToken, p.TableID = req.Bitable.AppToken, req.Bitable.TableID
	p.BitableSettings = projectSettings(req.Bitable)
	return s.rootService.saveProject(p)
}

func (s *WorkbenchService) saveProject(p *model.Project) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.ID == "" {
		p.GlobalLinks = nil
	}
	if p.Name == "" {
		return fmt.Errorf("项目名称不能为空")
	}
	if p.ID == "default" && len(p.AdminIDs) > 0 {
		return fmt.Errorf("默认项目由系统管理员维护")
	}
	if p.ID != "" && s.GetProject(p.ID) == nil {
		return fmt.Errorf("项目不存在")
	}
	if err := s.projectStore.SaveProject(p); err != nil {
		return err
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if ws := s.projectServices[p.ID]; ws != nil {
		ws.cfg.ApplyProjectSettings(p.GroupChatID, p.GroupName, projectBitable(p))
		ws.invalidateProjectSync()
		if err := ws.ensureDevelopmentList(); err != nil {
			log.Printf("刷新项目开发数据源登记失败：%v", err)
		}
	}
	return nil
}

func (s *WorkbenchService) invalidateProjectSync() {
	s.store.SetStatusFieldName(s.cfg.Snapshot().Bitable.FieldMapping.Status)
	s.bitableMu.Lock()
	s.bitableLastFullOK, s.bitableLastRun = time.Time{}, time.Time{}
	s.bitableGen++
	s.bitableMu.Unlock()
	s.bitableService.InvalidateFields()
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
