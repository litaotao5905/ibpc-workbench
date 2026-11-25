package service

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/model"
)

// ConversationSearchHit summarizes message-body matches for a single visible conversation.
type ConversationSearchHit struct {
	ConversationID string `json:"conversation_id"`
	MatchCount     int    `json:"match_count"`
	Snippet        string `json:"snippet"`
	SenderName     string `json:"sender_name,omitempty"`
	MatchedAt      string `json:"matched_at,omitempty"`
}

func tokenizeConversationQuery(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if utf8.RuneCountInString(raw) > 200 {
		runes := []rune(raw)
		raw = string(runes[:200])
	}
	parts := strings.Fields(strings.ToLower(raw))
	if len(parts) > 8 {
		parts = parts[:8]
	}
	return parts
}

func messageMatchesTokens(msg *model.Message, tokens []string) bool {
	if msg == nil || len(tokens) == 0 {
		return false
	}
	haystack := strings.ToLower(msg.Content + " " + msg.SenderName)
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func buildSearchSnippet(content string, tokens []string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(content), " ")
	if collapsed == "" {
		return ""
	}
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	lowerCollapsed := strings.ToLower(collapsed)
	byteIdx := -1
	for _, tok := range tokens {
		if idx := strings.Index(lowerCollapsed, tok); idx >= 0 {
			byteIdx = idx
			break
		}
	}
	startRune := 0
	if byteIdx > 0 {
		hitRune := utf8.RuneCountInString(collapsed[:byteIdx])
		startRune = hitRune - maxRunes/3
		if startRune < 0 {
			startRune = 0
		}
	}
	endRune := startRune + maxRunes
	if endRune > len(runes) {
		endRune = len(runes)
		startRune = endRune - maxRunes
		if startRune < 0 {
			startRune = 0
		}
	}
	out := string(runes[startRune:endRune])
	if startRune > 0 {
		out = "…" + strings.TrimLeft(out, " ")
	}
	if endRune < len(runes) {
		out = strings.TrimRight(out, " ") + "…"
	}
	return out
}

// SearchConversationMessages searches locally cached message bodies across already-authorized conversations.
func (s *WorkbenchService) SearchConversationMessages(convs []*model.Conversation, query string) []ConversationSearchHit {
	tokens := tokenizeConversationQuery(query)
	if len(tokens) == 0 || len(convs) == 0 {
		return []ConversationSearchHit{}
	}
	hits := make([]ConversationSearchHit, 0)
	type matchedItem struct {
		hit ConversationSearchHit
		ts  time.Time
	}
	matched := make([]matchedItem, 0)
	for _, conv := range convs {
		if conv == nil || conv.ID == "" {
			continue
		}
		msgs := s.store.GetMessagesByConversationID(conv.ID)
		if len(msgs) == 0 {
			continue
		}
		count := 0
		var newest *model.Message
		for _, m := range msgs {
			if !messageMatchesTokens(m, tokens) {
				continue
			}
			count++
			if newest == nil || !m.CreatedAt.Before(newest.CreatedAt) {
				newest = m
			}
		}
		if count == 0 || newest == nil {
			continue
		}
		snippet := buildSearchSnippet(newest.Content, tokens, 56)
		if snippet == "" {
			snippet = strings.TrimSpace(newest.SenderName)
		}
		matched = append(matched, matchedItem{
			ts: newest.CreatedAt,
			hit: ConversationSearchHit{
				ConversationID: conv.ID,
				MatchCount:     count,
				Snippet:        snippet,
				SenderName:     newest.SenderName,
				MatchedAt:      newest.CreatedAt.Format(time.RFC3339),
			},
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return matched[i].ts.After(matched[j].ts)
	})
	for _, m := range matched {
		hits = append(hits, m.hit)
	}
	return hits
}
