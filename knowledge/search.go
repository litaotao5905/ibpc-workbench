package knowledge

import (
	"context"
	"slices"
	"strings"
)

// Snapshot is a live, viewer-scoped projection from a trusted source adapter.
type Snapshot struct {
	ACL         ACL
	State       SyncState
	FieldDigest string
	Chunks      []Chunk
	// Set by the search service when applying an authorized snapshot to the index.
	Binding string
	Grant   string
}

// SourceRef binds a logical source ID to the current server-side configuration.
type SourceRef struct {
	Source
	Binding string
}

// Authority resolves live workbench permissions and source snapshots. Authorize
// returns a non-secret fingerprint for the currently verified workbench grant.
type Authority interface {
	Authorize(context.Context, string, string, string) (string, error)
	Sources(context.Context, string, string) ([]SourceRef, error)
	Snapshot(context.Context, SourceRef, bool) (Snapshot, error)
	Citations(context.Context, SourceRef, []string) (map[string]string, error)
}

// Index is the derived search index. It is private to the server and searched
// only through Searcher for any model or user-facing request.
type Index interface {
	ApplyAndSearch(Snapshot, Query) ([]Chunk, error)
	Reconcile(projectID, openID, grant string, current []SourceRef)
	Invalidate(projectID, openID string)
}

type searchService struct {
	authority Authority
	index     Index
}

func NewSearcher(authority Authority, index Index) Searcher {
	return &searchService{authority: authority, index: index}
}

func (s *searchService) AuthorizedSearch(ctx context.Context, projectID, openID string, scope Scope, query Query) (Result, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(openID) == "" || strings.TrimSpace(scope.Feature) == "" ||
		query.Limit < 0 || query.Limit > 100 {
		return Result{}, ErrInvalidQuery
	}
	if s.authority == nil || s.index == nil {
		return Result{}, ErrUnavailable
	}
	if query.Limit == 0 {
		query.Limit = 20
	}
	result, err := s.search(ctx, projectID, openID, scope, query)
	if err != nil {
		s.index.Invalidate(projectID, openID)
		return Result{}, err
	}
	return result, nil
}

func (s *searchService) search(ctx context.Context, projectID, openID string, scope Scope, query Query) (Result, error) {
	grant, err := s.authority.Authorize(ctx, projectID, openID, scope.Feature)
	if err != nil || grant == "" {
		return Result{}, ErrAccessDenied
	}
	sources, catalog, err := s.sources(ctx, projectID, openID, scope)
	if err != nil {
		return Result{}, err
	}
	s.index.Reconcile(projectID, openID, grant, catalog)
	snapshots := make([]Snapshot, len(sources))
	for i, source := range sources {
		snapshots[i], err = s.snapshot(ctx, source, scope.FirstPageOnly)
		if err != nil {
			return Result{}, err
		}
	}
	result := Result{Hits: []Chunk{}, Sources: []SyncState{}, Coverage: CoverageComplete}
	pending := make([][]Chunk, len(snapshots))
	remaining := query.Limit
	for i, snapshot := range snapshots {
		snapshot.Grant, snapshot.Binding = grant, sources[i].Binding
		sourceQuery := query
		sourceQuery.Limit = remaining
		hits, err := s.index.ApplyAndSearch(snapshot, sourceQuery)
		if err != nil {
			return Result{}, ErrUnavailable
		}
		for _, hit := range hits {
			if hit.Source != snapshot.State.Source || hit.Invalid {
				return Result{}, ErrUnavailable
			}
		}
		hits = hits[:min(remaining, len(hits))]
		if len(hits) > 0 {
			if err := s.addCitations(ctx, sources[i], hits); err != nil {
				return Result{}, err
			}
		}
		pending[i] = hits
		remaining -= len(hits)
		if snapshot.State.Coverage == CoveragePartial {
			result.Coverage = CoveragePartial
		}
	}
	for i, source := range sources {
		fresh, err := s.snapshot(ctx, source, scope.FirstPageOnly)
		if err != nil || !sameSnapshot(snapshots[i], fresh) {
			return Result{}, ErrAccessDenied
		}
		if len(pending[i]) > 0 {
			current := make(map[string]Chunk, len(fresh.Chunks))
			for _, chunk := range fresh.Chunks {
				current[chunk.RecordID] = chunk
			}
			for _, hit := range pending[i] {
				live, ok := current[hit.RecordID]
				if !ok || live.Version.Digest != hit.Version.Digest {
					return Result{}, ErrAccessDenied
				}
				live.URL = hit.URL
				result.Hits = append(result.Hits, live)
			}
		}
		result.Sources = append(result.Sources, fresh.State)
	}
	currentSources, catalog, err := s.sources(ctx, projectID, openID, scope)
	if err != nil || !slices.Equal(sources, currentSources) {
		return Result{}, ErrAccessDenied
	}
	currentGrant, err := s.authority.Authorize(ctx, projectID, openID, scope.Feature)
	if err != nil || currentGrant != grant || ctx.Err() != nil {
		return Result{}, ErrAccessDenied
	}
	s.index.Reconcile(projectID, openID, grant, catalog)
	return result, nil
}

func (s *searchService) sources(ctx context.Context, projectID, openID string, scope Scope) ([]SourceRef, []SourceRef, error) {
	all, err := s.authority.Sources(ctx, projectID, openID)
	if err != nil {
		return nil, nil, ErrAccessDenied
	}
	seen := make(map[string]bool)
	var selected []SourceRef
	for _, source := range all {
		if source.ProjectID != projectID || source.OpenID != openID || source.SourceID == "" || source.Type == "" || source.Binding == "" {
			return nil, nil, ErrAccessDenied
		}
		if seen[source.SourceID] {
			return nil, nil, ErrAccessDenied
		}
		seen[source.SourceID] = true
		if len(scope.SourceIDs) > 0 && !slices.Contains(scope.SourceIDs, source.SourceID) ||
			len(scope.SourceTypes) > 0 && !slices.Contains(scope.SourceTypes, source.Type) {
			continue
		}
		selected = append(selected, source)
	}
	for _, id := range scope.SourceIDs {
		if !slices.ContainsFunc(selected, func(source SourceRef) bool { return source.SourceID == id }) {
			return nil, nil, ErrAccessDenied
		}
	}
	slices.SortFunc(selected, func(a, b SourceRef) int { return strings.Compare(a.SourceID, b.SourceID) })
	return selected, all, nil
}

func (s *searchService) snapshot(ctx context.Context, source SourceRef, firstPageOnly bool) (Snapshot, error) {
	snapshot, err := s.authority.Snapshot(ctx, source, firstPageOnly)
	if err != nil || snapshot.ACL.Source != source.Source || snapshot.ACL.Proof == "" || snapshot.ACL.CheckedAt.IsZero() ||
		snapshot.State.Source != source.Source || snapshot.State.Invalid || snapshot.State.Version.Digest == "" || snapshot.FieldDigest == "" ||
		(snapshot.State.Coverage != CoverageComplete && snapshot.State.Coverage != CoveragePartial) {
		return Snapshot{}, ErrAccessDenied
	}
	for _, chunk := range snapshot.Chunks {
		if chunk.Source != source.Source || chunk.Invalid || chunk.RecordID == "" || chunk.URL == "" || chunk.Version.Digest == "" {
			return Snapshot{}, ErrAccessDenied
		}
	}
	return snapshot, nil
}

func (s *searchService) addCitations(ctx context.Context, source SourceRef, hits []Chunk) error {
	recordIDs := make([]string, len(hits))
	for i, hit := range hits {
		recordIDs[i] = hit.RecordID
	}
	citations, err := s.authority.Citations(ctx, source, recordIDs)
	if err != nil {
		return ErrAccessDenied
	}
	for i := range hits {
		link := citations[hits[i].RecordID]
		if link == "" {
			return ErrAccessDenied
		}
		hits[i].URL = link
	}
	return nil
}

func sameSnapshot(a, b Snapshot) bool {
	return a.ACL.Proof == b.ACL.Proof && a.FieldDigest == b.FieldDigest &&
		a.State.Version == b.State.Version && a.State.Coverage == b.State.Coverage
}
