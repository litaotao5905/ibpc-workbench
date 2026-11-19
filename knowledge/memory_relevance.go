package knowledge

import (
	"context"
	"sort"
	"strings"
)

const (
	// DefaultMemoryMatchLimit is used when the caller supplies zero.
	DefaultMemoryMatchLimit = 10
	// MaxMemoryMatchLimit bounds the ranked candidates passed to source checks.
	MaxMemoryMatchLimit = 20
)

// TrustedMemoryCandidate is supplied by the project memory service after it
// filters to the trusted state. ProjectID must come from stored project scope.
type TrustedMemoryCandidate struct {
	ProjectID string
	ID        string
	Text      string
}

// MemoryTextHit only identifies a lexical candidate. It carries no access proof.
type MemoryTextHit struct {
	ID    string
	Score int
}

type MemoryTextMatches struct {
	// Matched is the number of lexical matches in the selected project before
	// truncation. It is internal and must not be exposed as an authorized count.
	Matched int
	Hits    []MemoryTextHit
}

// RankTrustedMemory ranks current-project candidates and retains at most limit
// hits. Ties preserve input order, so callers can pass newest-first candidates.
// The caller must verify the selected memory's status, content policy, source
// permissions and current versions before returning any data to a user or AI.
func RankTrustedMemory(ctx context.Context, projectID, query string, candidates []TrustedMemoryCandidate, limit int) (MemoryTextMatches, error) {
	if strings.TrimSpace(projectID) == "" || limit < 0 || limit > MaxMemoryMatchLimit {
		return MemoryTextMatches{}, ErrInvalidQuery
	}
	if err := ctx.Err(); err != nil {
		return MemoryTextMatches{}, err
	}
	if limit == 0 {
		limit = DefaultMemoryMatchLimit
	}

	matcher := NewTextMatcher(query)
	result := MemoryTextMatches{Hits: make([]MemoryTextHit, 0, min(limit, len(candidates)))}
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return MemoryTextMatches{}, err
		}
		if candidate.ProjectID != projectID || candidate.ID == "" || strings.TrimSpace(candidate.Text) == "" {
			continue
		}
		score, matched := matcher.Match(candidate.Text)
		if !matched {
			continue
		}
		result.Matched++
		position := sort.Search(len(result.Hits), func(i int) bool { return result.Hits[i].Score < score })
		if position == limit {
			continue
		}
		if len(result.Hits) < limit {
			result.Hits = append(result.Hits, MemoryTextHit{})
		}
		copy(result.Hits[position+1:], result.Hits[position:])
		result.Hits[position] = MemoryTextHit{ID: candidate.ID, Score: score}
	}
	if err := ctx.Err(); err != nil {
		return MemoryTextMatches{}, err
	}
	return result, nil
}
