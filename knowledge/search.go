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

// CandidateCatalog contains project bindings for a search scope. A binding is
// not proof of access. Limited reports that the provider omitted some in-scope
// sources, for example when bounding discovery in a large project.
type CandidateCatalog struct {
	Sources []SourceRef
	Limited bool
}

// ScopedAuthority resolves candidate metadata without fetching unrelated source
// contents. Snapshot and Citations still authorize every selected source.
type ScopedAuthority interface {
	CandidateSources(context.Context, string, string, Scope) (CandidateCatalog, error)
}

// Index is the derived search index. It is private to the server and searched
// only through Searcher for any model or user-facing request.
type Index interface {
	ApplyAndSearch(Snapshot, Query) ([]Chunk, error)
	Reconcile(projectID, openID, grant string, current []SourceRef)
	Invalidate(projectID, openID string)
}

// ScopedIndex can reconcile a filtered catalog without evicting unrelated data.
type ScopedIndex interface {
	ReconcileScope(projectID, openID, grant string, scope Scope, catalog CandidateCatalog)
	InvalidateSource(Source)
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
	sources, catalog, scoped, err := s.sources(ctx, projectID, openID, scope)
	if err != nil {
		return Result{}, err
	}
	s.reconcile(projectID, openID, grant, scope, catalog, scoped)
	result := Result{Hits: []Chunk{}, Sources: []SyncState{}, Coverage: CoverageComplete}
	if catalog.Limited {
		result.Coverage = CoveragePartial
	}
	type candidate struct {
		source SourceRef
		stamp  Snapshot
		hits   []Chunk
	}
	candidates := make([]candidate, 0, len(sources))
	remaining := query.Limit
	for _, source := range sources {
		snapshot, err := s.snapshot(ctx, source, scope.FirstPageOnly)
		if err != nil {
			if !scoped || len(scope.SourceIDs) > 0 || ctx.Err() != nil {
				return Result{}, err
			}
			// Discovery can include inaccessible bindings. No content, references
			// or per-source status for such a binding leave the search.
			if index, ok := s.index.(ScopedIndex); ok {
				index.InvalidateSource(source.Source)
			}
			result.Coverage = CoveragePartial
			result.Unverified = true
			continue
		}
		snapshot.Grant, snapshot.Binding = grant, source.Binding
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
		// Keep only the proof and selected hits across the second snapshot.
		snapshot.Chunks = nil
		candidates = append(candidates, candidate{source, snapshot, hits})
		remaining -= len(hits)
		if snapshot.State.Coverage == CoveragePartial {
			result.Coverage = CoveragePartial
		}
	}
	for _, item := range candidates {
		if len(item.hits) > 0 {
			if err := s.addCitations(ctx, item.source, item.hits); err != nil {
				return Result{}, err
			}
		}
		fresh, err := s.snapshot(ctx, item.source, scope.FirstPageOnly)
		if err != nil || !sameSnapshot(item.stamp, fresh) {
			return Result{}, ErrAccessDenied
		}
		if len(item.hits) > 0 {
			hits, err := verifyHits(item.hits, fresh.Chunks)
			if err != nil {
				return Result{}, err
			}
			result.Hits = append(result.Hits, hits...)
		}
		result.Sources = append(result.Sources, fresh.State)
	}
	currentSources, catalogAfter, _, err := s.sources(ctx, projectID, openID, scope)
	if err != nil || !slices.Equal(sources, currentSources) || catalog.Limited != catalogAfter.Limited {
		return Result{}, ErrAccessDenied
	}
	currentGrant, err := s.authority.Authorize(ctx, projectID, openID, scope.Feature)
	if err != nil || currentGrant != grant || ctx.Err() != nil {
		return Result{}, ErrAccessDenied
	}
	s.reconcile(projectID, openID, grant, scope, catalogAfter, scoped)
	return result, nil
}

func verifyHits(hits, fresh []Chunk) ([]Chunk, error) {
	selected := make(map[string]int, len(hits))
	for i, hit := range hits {
		if _, duplicate := selected[hit.RecordID]; duplicate {
			return nil, ErrAccessDenied
		}
		selected[hit.RecordID] = i
	}
	checked := make([]Chunk, len(hits))
	for _, live := range fresh {
		i, ok := selected[live.RecordID]
		if !ok {
			continue
		}
		if live.Version.Digest != hits[i].Version.Digest {
			return nil, ErrAccessDenied
		}
		live.URL = hits[i].URL
		checked[i] = live
		delete(selected, live.RecordID)
	}
	if len(selected) != 0 {
		return nil, ErrAccessDenied
	}
	return checked, nil
}

// Includes applies both ID and type selectors to a project binding.
func (scope Scope) Includes(source Source) bool {
	return (len(scope.SourceIDs) == 0 || slices.Contains(scope.SourceIDs, source.SourceID)) &&
		(len(scope.SourceTypes) == 0 || slices.Contains(scope.SourceTypes, source.Type))
}

func (s *searchService) reconcile(projectID, openID, grant string, scope Scope, catalog CandidateCatalog, scoped bool) {
	if !scoped {
		s.index.Reconcile(projectID, openID, grant, catalog.Sources)
	} else if index, ok := s.index.(ScopedIndex); ok {
		index.ReconcileScope(projectID, openID, grant, scope, catalog)
	}
}

func (s *searchService) sources(ctx context.Context, projectID, openID string, scope Scope) ([]SourceRef, CandidateCatalog, bool, error) {
	var catalog CandidateCatalog
	var err error
	provider, scoped := s.authority.(ScopedAuthority)
	if scoped {
		catalog, err = provider.CandidateSources(ctx, projectID, openID, scope)
	} else {
		catalog.Sources, err = s.authority.Sources(ctx, projectID, openID)
	}
	if err != nil {
		return nil, CandidateCatalog{}, scoped, ErrAccessDenied
	}
	seen := make(map[Source]bool)
	selectedIDs := make(map[string]bool)
	var selected []SourceRef
	for _, source := range catalog.Sources {
		if source.ProjectID != projectID || source.OpenID != openID || source.SourceID == "" || source.Type == "" || source.Binding == "" ||
			seen[source.Source] {
			return nil, CandidateCatalog{}, scoped, ErrAccessDenied
		}
		seen[source.Source] = true
		if scope.Includes(source.Source) {
			selected = append(selected, source)
			selectedIDs[source.SourceID] = true
		}
	}
	for _, id := range scope.SourceIDs {
		if !selectedIDs[id] {
			return nil, CandidateCatalog{}, scoped, ErrAccessDenied
		}
	}
	slices.SortFunc(selected, func(a, b SourceRef) int {
		if a.SourceID != b.SourceID {
			return strings.Compare(a.SourceID, b.SourceID)
		}
		return strings.Compare(string(a.Type), string(b.Type))
	})
	return selected, catalog, scoped, nil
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
