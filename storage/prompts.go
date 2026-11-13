package storage

import (
	"maps"
	"slices"
	"strings"

	"ibpc-workbench/model"
)

// 个人提示词与个人 Skill：存在项目自己的库里（每个项目一份），key 为 open_id，每人只读写自己的。

func clonePrompt(p *model.PersonalPrompt) *model.PersonalPrompt {
	if p == nil {
		return nil
	}
	cp := *p
	cp.SkillIDs = slices.Clone(p.SkillIDs)
	return &cp
}

// GetPersonalPrompts 某人在本项目的全部个人提示词（副本，key=菜单 ID）
func (s *Store) GetPersonalPrompts(openID string) map[string]*model.PersonalPrompt {
	openID = strings.TrimSpace(openID)
	out := make(map[string]*model.PersonalPrompt)
	if openID == "" {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, v := range s.data.PersonalPrompts[openID] {
		out[k] = clonePrompt(v)
	}
	return out
}

// SavePersonalPrompt 保存某人某个菜单的个人提示词；p 为 nil 或模板与 Skill 都为空时删除。落盘失败回滚。
func (s *Store) SavePersonalPrompt(openID, menuID string, p *model.PersonalPrompt) error {
	openID, menuID = strings.TrimSpace(openID), strings.TrimSpace(menuID)
	if openID == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.PersonalPrompts
	next := maps.Clone(previous)
	if next == nil {
		next = make(map[string]map[string]*model.PersonalPrompt)
	}
	mine := maps.Clone(next[openID])
	if mine == nil {
		mine = make(map[string]*model.PersonalPrompt)
	}
	if p == nil || (strings.TrimSpace(p.Template) == "" && len(p.SkillIDs) == 0) {
		delete(mine, menuID)
	} else {
		mine[menuID] = clonePrompt(p)
	}
	if len(mine) == 0 {
		delete(next, openID)
	} else {
		next[openID] = mine
	}
	s.data.PersonalPrompts = next
	if err := s.save(); err != nil {
		s.data.PersonalPrompts = previous
		return err
	}
	return nil
}

// GetPersonalSkills 某人在本项目的 Skill 列表（副本）
func (s *Store) GetPersonalSkills(openID string) []model.PersonalSkill {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.data.PersonalSkills[openID])
}

// SavePersonalSkills 覆盖保存某人在本项目的 Skill 列表（空列表=删除）。落盘失败回滚。
func (s *Store) SavePersonalSkills(openID string, list []model.PersonalSkill) error {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return errNoOpenID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.PersonalSkills
	next := maps.Clone(previous)
	if next == nil {
		next = make(map[string][]model.PersonalSkill)
	}
	if len(list) == 0 {
		delete(next, openID)
	} else {
		next[openID] = slices.Clone(list)
	}
	s.data.PersonalSkills = next
	if err := s.save(); err != nil {
		s.data.PersonalSkills = previous
		return err
	}
	return nil
}
