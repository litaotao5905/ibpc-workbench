package service

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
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

// SaveProject 新增或修改项目。所有项目统一规则：协同群在未关联前可绑定，关联后不可修改，
// 一个群只能被一个项目关联；所有项目均支持独立维护成员、项目管理员与基础配置。
func (s *WorkbenchService) SaveProject(actor Actor, p *model.Project) error {
	return s.SaveProjectBackground(actor, p, nil, nil)
}

func (s *WorkbenchService) SaveProjectBackground(actor Actor, p *model.Project, files []ListAttachment, remove []string) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	s.projectChatSaveMu.Lock()
	defer s.projectChatSaveMu.Unlock()
	p.GroupChatID, p.GroupName = strings.TrimSpace(p.GroupChatID), strings.TrimSpace(p.GroupName)
	if old := s.GetProject(p.ID); p.ID != "" && old != nil {
		if old.GroupChatID != "" {
			p.GroupChatID, p.GroupName = old.GroupChatID, old.GroupName
		} else if p.GroupChatID == "" && p.ID == "default" {
			snap := s.cfg.Snapshot()
			p.GroupChatID, p.GroupName = strings.TrimSpace(snap.Feishu.GroupChatID), strings.TrimSpace(snap.Feishu.GroupName)
		}
		p.MembersManaged = true
	} else if p.GroupChatID == "" {
		return fmt.Errorf("请选择要关联的飞书协同群")
	} else {
		p.MembersManaged = true
	}
	if p.GroupChatID != "" {
		if owner := s.projectOwningChat(p.GroupChatID, p.ID); owner != "" {
			return fmt.Errorf("该飞书群已关联项目「%s」，一个群只能关联一个项目", owner)
		}
	}
	if err := s.normalizeCommChats(p); err != nil {
		return err
	}
	return s.saveProjectWithUploads(p, files, remove)
}

// projectOwningChat 已关联该群的其他项目名称（不含 selfID）。
func (s *WorkbenchService) projectOwningChat(chatID, selfID string) string {
	for _, p := range s.ListProjects() {
		if p.ID == selfID {
			continue
		}
		if cid, _ := s.ProjectChat(p); cid == chatID {
			return p.Name
		}
	}
	return ""
}

// ProjectChat 项目关联的协同群；若旧版主项目尚未落盘 group_chat_id，兼容回落到系统配置。
func (s *WorkbenchService) ProjectChat(p *model.Project) (string, string) {
	if p == nil {
		return "", ""
	}
	if p.GroupChatID != "" {
		return p.GroupChatID, p.GroupName
	}
	if p.ID == "default" {
		snap := s.cfg.Snapshot()
		return snap.Feishu.GroupChatID, snap.Feishu.GroupName
	}
	return "", ""
}

// ProjectChatOption 新建项目时可选的飞书群：当前登录人所在的群，已被其他项目关联的标出项目名
type ProjectChatOption struct {
	feishu.ChatInfo
	UsedBy string `json:"used_by,omitempty"`
}

// ListProjectChatOptions 调用方须持有 actorMu 且已装载登录人的个人令牌（HTTP 中间件已处理）。
func (s *WorkbenchService) ListProjectChatOptions() ([]ProjectChatOption, error) {
	var chats []feishu.ChatInfo
	if snap := s.cfg.Snapshot(); snap.Server.Mock || s.imService == nil {
		chats = []feishu.ChatInfo{{ChatID: snap.Feishu.GroupChatID, Name: snap.Feishu.GroupName}, {ChatID: "oc_mock_demo", Name: "演示协同群"}}
	} else {
		var err error
		if chats, err = s.imService.ListChats(); err != nil {
			return nil, err
		}
	}
	out := make([]ProjectChatOption, 0, len(chats))
	for _, c := range chats {
		if strings.TrimSpace(c.ChatID) == "" {
			continue
		}
		out = append(out, ProjectChatOption{ChatInfo: c, UsedBy: s.projectOwningChat(c.ChatID, "")})
	}
	return out, nil
}

// CanAccessProject 统一按系统管理员、项目管理员与项目成员校验项目访问权限。
func CanAccessProject(p *model.Project, user *model.WorkbenchUser) bool {
	return p != nil && user != nil && (user.Role == model.RoleAdmin ||
		slices.Contains(p.MemberIDs, user.OpenID) || slices.Contains(p.AdminIDs, user.OpenID))
}

func CanManageProject(p *model.Project, user *model.WorkbenchUser) bool {
	return p != nil && user != nil && (user.Role == model.RoleAdmin || slices.Contains(p.AdminIDs, user.OpenID))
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
	// 协同群在新建项目时关联，之后不随数据源配置变化
	p.AppToken, p.TableID = req.Bitable.AppToken, req.Bitable.TableID
	p.BitableSettings = projectSettings(req.Bitable)
	return s.rootService.saveProject(p)
}

func (s *WorkbenchService) saveProject(p *model.Project) error {
	return s.saveProjectWithUploads(p, nil, nil)
}

func (s *WorkbenchService) saveProjectWithUploads(p *model.Project, files []ListAttachment, remove []string) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.ID == "" {
		p.GlobalLinks = nil
	}
	if p.Name == "" {
		return fmt.Errorf("项目名称不能为空")
	}
	if p.ID != "" && s.GetProject(p.ID) == nil {
		return fmt.Errorf("项目不存在")
	}
	if err := s.commitProjectBackground(p, files, remove); err != nil {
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

// migrateProjectsUniformRules 一次性将历史主项目的全员可见状态、文案与系统群迁移为统一的项目规则。
func (s *WorkbenchService) migrateProjectsUniformRules() {
	if s.projectStore == nil || s.store == nil {
		return
	}
	d := s.projectStore.GetProject("default")
	if d == nil {
		return
	}
	changed := false
	if !d.MembersManaged {
		seen := make(map[string]struct{}, len(d.MemberIDs)+len(d.AdminIDs))
		for _, id := range d.MemberIDs {
			seen[id] = struct{}{}
		}
		for _, id := range d.AdminIDs {
			seen[id] = struct{}{}
		}
		for _, u := range s.store.ListWorkbenchUsers() {
			if u.OpenID == "" {
				continue
			}
			if _, ok := seen[u.OpenID]; !ok {
				d.MemberIDs = append(d.MemberIDs, u.OpenID)
				seen[u.OpenID] = struct{}{}
			}
		}
		d.MembersManaged = true
		changed = true
	}
	if d.Description == "默认主项目（面向百胜 iBPC 实施工程）" {
		d.Description = "面向百胜 iBPC 实施工程"
		changed = true
	}
	if cid := strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupChatID); d.GroupChatID == "" && cid != "" {
		if s.projectOwningChat(cid, d.ID) == "" {
			d.GroupChatID = cid
			d.GroupName = strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupName)
			changed = true
		}
	}
	if changed {
		if err := s.projectStore.SaveProject(d); err != nil {
			log.Printf("⚠️ 迁移项目统一规则失败: %v", err)
		}
	}
}

func (s *WorkbenchService) invalidateProjectSync() {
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

// GetMergedWorkspaceLinks 获取项目默认项及指定范围的个人关联。scope=global 只返回默认项。
func (s *WorkbenchService) GetMergedWorkspaceLinks(actor Actor, projectID, scope string) ([]model.WorkspaceLink, error) {
	if actor.OpenID == "" {
		return nil, ErrNoActor
	}
	var personal []model.WorkspaceLink
	switch scope {
	case "global":
	case "":
		personal = s.store.GetWorkspaceLinks(actor.OpenID, scope)
	default:
		var err error
		personal, err = s.GetWorkspaceLinks(actor, scope)
		if err != nil {
			return nil, err
		}
	}

	proj := s.GetProject(projectID)
	merged := make([]model.WorkspaceLink, 0)
	if proj != nil {
		merged = make([]model.WorkspaceLink, 0, len(proj.GlobalLinks)+len(personal))
		for _, link := range proj.GlobalLinks {
			link.IsGlobal = true
			merged = append(merged, link)
		}
	}
	return append(merged, personal...), nil
}

func (s *WorkbenchService) isCollaborationChat(chatID string) bool {
	root := s.commChatRoot()
	if chatID == "" {
		return false
	}
	if strings.TrimSpace(root.cfg.Snapshot().Feishu.GroupChatID) == chatID {
		return true
	}
	for _, p := range root.ListProjects() {
		if strings.TrimSpace(p.GroupChatID) == chatID {
			return true
		}
	}
	return false
}

func (s *WorkbenchService) normalizeCommChats(p *model.Project) error {
	seen := make(map[string]bool)
	var chats []model.CommChat
	for _, chat := range p.CommChats {
		chat.ChatID, chat.Name = strings.TrimSpace(chat.ChatID), strings.TrimSpace(chat.Name)
		if chat.ChatID == "" || seen[chat.ChatID] {
			continue
		}
		if chat.ChatID == p.GroupChatID || s.isCollaborationChat(chat.ChatID) {
			return fmt.Errorf("呆呆鸟协同群（%s）不能添加为关联沟通群", chat.ChatID)
		}
		if !feishu.ValidResourceID(chat.ChatID) {
			return fmt.Errorf("沟通群 ID 无效：%s", chat.ChatID)
		}
		seen[chat.ChatID] = true
		chats = append(chats, chat)
	}
	p.CommChats = chats
	return nil
}

func (s *WorkbenchService) ListBotChatOptions() ([]model.CommChat, error) {
	chats := mockCommChats()
	if !s.cfg.Snapshot().Server.Mock {
		items, err := s.imService.ListBotChats()
		if err != nil {
			return nil, err
		}
		chats = make([]model.CommChat, 0, len(items))
		for _, item := range items {
			chats = append(chats, model.CommChat{ChatID: strings.TrimSpace(item.ChatID), Name: strings.TrimSpace(item.Name)})
		}
	}
	out := make([]model.CommChat, 0, len(chats))
	seen := make(map[string]bool)
	for _, chat := range chats {
		if chat.ChatID == "" || seen[chat.ChatID] || s.isCollaborationChat(chat.ChatID) {
			continue
		}
		seen[chat.ChatID] = true
		out = append(out, chat)
	}
	return out, nil
}
