package service

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TicketSearchRequest carries the server-resolved scope mapped to A's
// AuthorizedSearch. The adapter must forward every scope restriction.
type TicketSearchRequest struct {
	ProjectID string
	OpenID    string
	ListID    string
	Feature   string
	Text      string
	Limit     int
}

type TicketSearchHit struct {
	ProjectID string
	OpenID    string
	SourceID  string
	RecordID  string
	URL       string
}

type TicketSearchResult struct {
	Hits    []TicketSearchHit
	Partial bool
}

// TicketAuthorizedSearch must apply the knowledge service's project, feature
// and source ACL gates. A nil adapter keeps similar-ticket search disabled.
type TicketAuthorizedSearch func(context.Context, TicketSearchRequest) (TicketSearchResult, error)

type ticketSearchState struct {
	sync.RWMutex
	search   TicketAuthorizedSearch
	liveOnce sync.Once
	live     TicketAuthorizedSearch
}

func (s *WorkbenchService) ticketSearchService() *ticketSearchState {
	if s.rootService != nil {
		return &s.rootService.ticketSearch
	}
	return &s.ticketSearch
}

func (s *WorkbenchService) SetTicketAuthorizedSearch(search TicketAuthorizedSearch) {
	state := s.ticketSearchService()
	state.Lock()
	defer state.Unlock()
	state.search = search
}

type TicketEvidence struct {
	SourceID  string `json:"source_id"`
	RecordID  string `json:"record_id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Reason    string `json:"reason"`
	Uncertain bool   `json:"uncertain"`
}

func (s *WorkbenchService) ticketSimilar(ctx context.Context, scope ticketScope, openID, message string) ([]TicketEvidence, *TicketWarning) {
	unavailable := &TicketWarning{Code: "similar_search_unavailable", Message: "暂时无法验证相似问题的访问权限。"}
	state := s.ticketSearchService()
	state.RLock()
	search := state.search
	state.RUnlock()
	if search == nil {
		// A's searcher is project-bound. Explicit test injection is shared by
		// the root, while the default gateway is initialized per project.
		s.ticketSearch.liveOnce.Do(func() {
			s.ticketSearch.live = s.newTicketAuthorizedSearch()
		})
		search = s.ticketSearch.live
	}
	if search == nil {
		return nil, unavailable
	}
	const limit = 5
	searchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result, err := search(searchCtx, TicketSearchRequest{
		ProjectID: scope.projectID, OpenID: openID, ListID: scope.list.ID,
		Feature: "issue-assist", Text: clipRunes(message, 500), Limit: limit,
	})
	if err != nil || searchCtx.Err() != nil {
		return nil, unavailable
	}
	evidence := []TicketEvidence{}
	if len(result.Hits) > 0 {
		byID := make(map[string]map[string]string, len(scope.visible.Records))
		for _, row := range scope.visible.Records {
			byID[row.RecordID] = row.Fields
		}
		for _, hit := range result.Hits {
			row, visible := byID[hit.RecordID]
			if !visible || hit.ProjectID != scope.projectID || hit.OpenID != openID ||
				hit.SourceID != scope.list.ID || !ticketEvidenceURL(hit.URL) {
				continue
			}
			title := clipRunes(strings.TrimSpace(row[scope.list.TitleField]), 120)
			reason := ticketSimilarityReason(title, message)
			if title == "" {
				title = "清单历史条目"
			}
			evidence = append(evidence, TicketEvidence{
				SourceID: hit.SourceID, RecordID: hit.RecordID, Title: title, URL: hit.URL,
				Reason: reason, Uncertain: true,
			})
			delete(byID, hit.RecordID)
			if len(evidence) == limit {
				break
			}
		}
	}
	if result.Partial {
		return evidence, &TicketWarning{Code: "similar_search_partial", Message: "历史索引仅覆盖部分记录。"}
	}
	return evidence, nil
}

func ticketSimilarityReason(title, message string) string {
	lowerMessage := strings.ToLower(clipRunes(message, 500))
	runes := []rune(title)
	for size := min(len(runes), 12); size >= 3; size-- {
		for start := 0; start+size <= len(runes); start++ {
			phrase := string(runes[start : start+size])
			if strings.TrimSpace(phrase) != "" && strings.Contains(lowerMessage, strings.ToLower(phrase)) {
				return "历史标题和本轮描述均包含「" + phrase + "」，请核对是否同一问题。"
			}
		}
	}
	return "授权索引按本轮描述找到了相关历史条目，请核对是否同一问题。"
}

func ticketEvidenceURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "feishu.cn" || strings.HasSuffix(host, ".feishu.cn") ||
		host == "larksuite.com" || strings.HasSuffix(host, ".larksuite.com")
}
