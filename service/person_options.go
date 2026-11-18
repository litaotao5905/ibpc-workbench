package service

import (
	"sort"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

const personChatMembersTTL = 5 * time.Minute

type personCacheState struct {
	mu        sync.Mutex
	chatID    string
	items     []feishu.ChatMember
	fetchedAt time.Time
}

// ListPersonOptions 返回可搜索的团队人员候选列表（按姓名去重/合并 通讯录、工作台账号与项目协同群成员）。
func (s *WorkbenchService) ListPersonOptions(query string) []model.PersonOption {
	dir := s.personDirectory()
	out := make([]model.PersonOption, 0, len(dir))
	q := strings.ToLower(strings.TrimSpace(query))
	for _, opt := range dir {
		if q != "" && !personMatchesQuery(opt, q) {
			continue
		}
		out = append(out, opt)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, nj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].OpenID < out[j].OpenID
	})
	return out
}

func personMatchesQuery(opt model.PersonOption, q string) bool {
	for _, field := range []string{opt.Name, opt.EnName, opt.OpenID, opt.Role, opt.Email} {
		if field != "" && strings.Contains(strings.ToLower(field), q) {
			return true
		}
	}
	return false
}

// personDirectory 收集以 open_id 为键的人员映射，供人员字段搜索和名字->open_id 解析使用。
func (s *WorkbenchService) personDirectory() map[string]model.PersonOption {
	merged := make(map[string]model.PersonOption)
	merge := func(opt model.PersonOption) {
		id := strings.TrimSpace(opt.OpenID)
		if id == "" {
			return
		}
		opt.OpenID = id
		opt.Name = strings.TrimSpace(opt.Name)
		opt.EnName = strings.TrimSpace(opt.EnName)
		opt.AvatarURL = strings.TrimSpace(opt.AvatarURL)
		opt.Role = strings.TrimSpace(opt.Role)
		opt.Email = strings.TrimSpace(opt.Email)

		cur, ok := merged[id]
		if !ok {
			if opt.Name == "" {
				opt.Name = opt.EnName
			}
			merged[id] = opt
			return
		}
		if cur.Name == "" {
			cur.Name = opt.Name
		}
		if cur.EnName == "" {
			cur.EnName = opt.EnName
		}
		if cur.AvatarURL == "" {
			cur.AvatarURL = opt.AvatarURL
		}
		if cur.Role == "" {
			cur.Role = opt.Role
		}
		if cur.Email == "" {
			cur.Email = opt.Email
		}
		merged[id] = cur
	}

	// 1. 飞书通讯录数据表缓存（含业务角色与邮箱，过滤呆呆鸟等无 open_id 机器人）
	if s.store != nil {
		for _, m := range s.store.GetProjectMembers() {
			if strings.TrimSpace(m.OpenID) == "" {
				continue
			}
			merge(model.PersonOption{
				OpenID:    m.OpenID,
				Name:      m.Name,
				AvatarURL: m.AvatarURL,
				Role:      m.Role,
				Email:     m.Email,
			})
		}
	}

	// 2. 工作台已开通账号（受 MembersManaged 项目范围约束时只合入项目成员）
	var allowedMembers map[string]bool
	if s.projectStore != nil && s.projectID != "" {
		if proj := s.projectStore.GetProject(s.projectID); proj != nil && proj.MembersManaged {
			allowedMembers = make(map[string]bool, len(proj.MemberIDs)+len(proj.AdminIDs))
			for _, id := range proj.MemberIDs {
				allowedMembers[strings.TrimSpace(id)] = true
			}
			for _, id := range proj.AdminIDs {
				allowedMembers[strings.TrimSpace(id)] = true
			}
		}
	}
	if s.accountStore != nil {
		for _, u := range s.accountStore.ListWorkbenchUsers() {
			if u == nil || strings.TrimSpace(u.OpenID) == "" {
				continue
			}
			if allowedMembers != nil && !allowedMembers[u.OpenID] {
				continue
			}
			roleLabel := ""
			if u.Role == model.RoleAdmin {
				roleLabel = "管理员"
			}
			merge(model.PersonOption{
				OpenID:    u.OpenID,
				Name:      u.Name,
				EnName:    u.EnName,
				AvatarURL: u.AvatarURL,
				Role:      roleLabel,
				Email:     u.Email,
			})
		}
	}

	// 3. 项目协同群成员（带 5 分钟缓存，Mock/离线或无权限时静默跳过）
	for _, cm := range s.cachedChatMembers() {
		merge(model.PersonOption{
			OpenID: cm.OpenID,
			Name:   cm.Name,
		})
	}

	for id, opt := range merged {
		if opt.Name == "" {
			opt.Name = id
			merged[id] = opt
		}
	}
	return merged
}

func (s *WorkbenchService) cachedChatMembers() []feishu.ChatMember {
	if s.cfg == nil || s.imService == nil {
		return nil
	}
	snap := s.cfg.Snapshot()
	chatID := strings.TrimSpace(snap.Feishu.GroupChatID)
	if snap.Server.Mock || chatID == "" || !feishu.ValidLinkToken(chatID) {
		return nil
	}

	s.personCache.mu.Lock()
	if s.personCache.chatID == chatID && time.Since(s.personCache.fetchedAt) < personChatMembersTTL && s.personCache.items != nil {
		items := append([]feishu.ChatMember(nil), s.personCache.items...)
		s.personCache.mu.Unlock()
		return items
	}
	s.personCache.mu.Unlock()

	items, err := s.imService.ListChatMembers(chatID)
	if err != nil {
		return nil
	}

	s.personCache.mu.Lock()
	s.personCache.chatID = chatID
	s.personCache.items = append([]feishu.ChatMember(nil), items...)
	s.personCache.fetchedAt = time.Now()
	s.personCache.mu.Unlock()
	return items
}
