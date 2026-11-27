package storage

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// GetConvArchives 返回某人的归档表（拷贝），已不存在的会话会被剔除。
func (s *Store) GetConvArchives(openID string) map[string]int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]int64{}
	for id, t := range s.data.ConvArchives[openID] {
		if s.data.Conversations[id] != nil {
			out[id] = t
		}
	}
	return out
}

// SetConvArchive 归档 / 取消归档（每人独立）。归档时若该会话已置顶则同步取消置顶；状态未变化时幂等返回 nil。
func (s *Store) SetConvArchive(openID, convID string, archived bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Conversations[convID] == nil {
		return fmt.Errorf("会话不存在: %s", convID)
	}
	oldArch := s.data.ConvArchives[openID]
	_, wasArchived := oldArch[convID]
	_, wasPinned := s.data.ConvPins[openID][convID]
	if archived == wasArchived && !(archived && wasPinned) {
		return nil
	}

	prevArch := s.data.ConvArchives
	prevPins := s.data.ConvPins

	nextArch := maps.Clone(oldArch)
	if archived {
		if nextArch == nil {
			nextArch = make(map[string]int64)
		}
		if !wasArchived {
			nextArch[convID] = time.Now().UnixMilli()
		}
	} else {
		delete(nextArch, convID)
	}
	s.data.ConvArchives = maps.Clone(prevArch)
	if s.data.ConvArchives == nil {
		s.data.ConvArchives = make(map[string]map[string]int64)
	}
	if len(nextArch) == 0 {
		delete(s.data.ConvArchives, openID)
	} else {
		s.data.ConvArchives[openID] = nextArch
	}

	if archived && wasPinned {
		nextPins := maps.Clone(s.data.ConvPins[openID])
		delete(nextPins, convID)
		s.data.ConvPins = maps.Clone(prevPins)
		if s.data.ConvPins == nil {
			s.data.ConvPins = make(map[string]map[string]int64)
		}
		if len(nextPins) == 0 {
			delete(s.data.ConvPins, openID)
		} else {
			s.data.ConvPins[openID] = nextPins
		}
	}

	if err := s.save(); err != nil {
		s.data.ConvArchives = prevArch
		s.data.ConvPins = prevPins
		return err
	}
	return nil
}

// UnarchiveOnMention 新消息命中 @本人 时，自动为相关归档用户取消归档并落盘，返回被唤醒的 open_id 列表。
// 跳过发送者本人；不含 @所有人/all。mentionOpenIDs 非空时按 open_id 命中；为空时退化为 content 精确包含 @姓名。
func (s *Store) UnarchiveOnMention(convID, senderOpenID, senderName, content string, mentionOpenIDs []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Conversations[convID] == nil {
		return nil
	}

	mentionSet := map[string]bool{}
	for _, id := range mentionOpenIDs {
		id = strings.TrimSpace(id)
		if id == "" || isAllMentionID(id) {
			continue
		}
		mentionSet[id] = true
	}
	useMentions := len(mentionOpenIDs) > 0

	var awakened []string
	prevArch := s.data.ConvArchives
	changed := false
	nextRoot := maps.Clone(prevArch)
	if nextRoot == nil {
		nextRoot = make(map[string]map[string]int64)
	}

	for openID, archMap := range prevArch {
		if _, ok := archMap[convID]; !ok {
			continue
		}
		name := s.archiveUserNameLocked(openID)
		// 跳过本人发出的消息：open_id 匹配；senderOpenID 为空时若姓名能确认是本人也跳过
		if senderOpenID != "" {
			if openID == senderOpenID {
				continue
			}
		} else if name != "" && strings.TrimSpace(senderName) != "" && name == strings.TrimSpace(senderName) {
			continue
		}

		hit := false
		if useMentions {
			hit = mentionSet[openID]
		} else if containsExactAtMention(content, name) {
			// 不含 @所有人/all：仅精确匹配 @姓名，并检查后续字符边界避免前缀误命中
			hit = true
		}
		if !hit {
			continue
		}

		nextUser := maps.Clone(archMap)
		delete(nextUser, convID)
		if len(nextUser) == 0 {
			delete(nextRoot, openID)
		} else {
			nextRoot[openID] = nextUser
		}
		awakened = append(awakened, openID)
		changed = true
	}

	if !changed {
		return nil
	}
	if len(nextRoot) == 0 {
		nextRoot = nil
	}
	s.data.ConvArchives = nextRoot
	if err := s.save(); err != nil {
		s.data.ConvArchives = prevArch
		return nil
	}
	slices.Sort(awakened)
	return awakened
}

func (s *Store) archiveUserNameLocked(openID string) string {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return ""
	}
	if u := s.data.Users[openID]; u != nil {
		if n := strings.TrimSpace(u.Name); n != "" {
			return n
		}
	}
	if a := s.data.UserAuths[openID]; a != nil {
		if n := strings.TrimSpace(a.Name); n != "" {
			return n
		}
	}
	if m, ok := s.data.ProjectMembers[openID]; ok {
		if n := strings.TrimSpace(m.Name); n != "" {
			return n
		}
	}
	for _, m := range s.data.ProjectMembers {
		if m.OpenID == openID {
			if n := strings.TrimSpace(m.Name); n != "" {
				return n
			}
		}
	}
	if p, ok := s.data.SenderProfiles[openID]; ok {
		if n := strings.TrimSpace(p.Name); n != "" {
			return n
		}
	}
	return ""
}

func isAllMentionID(id string) bool {
	id = strings.TrimSpace(id)
	return id == "all" || id == "@_all" || strings.EqualFold(id, "all")
}

func isMentionIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func containsExactAtMention(content, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	needle := "@" + name
	for off := 0; off < len(content); {
		idx := strings.Index(content[off:], needle)
		if idx < 0 {
			return false
		}
		end := off + idx + len(needle)
		if end == len(content) {
			return true
		}
		nextRune, _ := utf8.DecodeRuneInString(content[end:])
		if !isMentionIdentRune(nextRune) {
			return true
		}
		off = end
	}
	return false
}
