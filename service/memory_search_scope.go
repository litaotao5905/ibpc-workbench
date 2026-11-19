package service

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"ibpc-workbench/knowledge"
)

// MemoryReuseScope narrows both raw knowledge and derived memory dependencies.
type MemoryReuseScope struct {
	SourceTypes []MemorySourceKind `json:"source_types,omitempty"`
	SourceIDs   []string           `json:"source_ids,omitempty"`
}

func (s MemoryReuseScope) valid() bool {
	if len(s.SourceIDs) > memoryMaxDependencies || len(s.SourceTypes) > 5 {
		return false
	}
	for _, id := range s.SourceIDs {
		if !safeMemoryID(id) {
			return false
		}
	}
	for _, kind := range s.SourceTypes {
		switch kind {
		case MemoryList, MemoryDocx, MemoryWiki, MemoryBackground, MemoryConversation:
		default:
			return false
		}
	}
	return true
}

func (s MemoryReuseScope) allowsKind(kind MemorySourceKind) bool {
	return len(s.SourceTypes) == 0 || slices.Contains(s.SourceTypes, kind)
}

func (s MemoryReuseScope) allows(ref MemorySourceRef) bool {
	return s.allowsKind(ref.Kind) && (len(s.SourceIDs) == 0 || slices.Contains(s.SourceIDs, ref.SourceID))
}

type memoryCatalogKey struct{}

// Only D-issued searches supply this metadata. It prunes discovery in the
// existing integration authority; it never grants access to a source.
type memoryCatalogRequest struct {
	projectID string
	openID    string
	scope     MemoryReuseScope
	partial   atomic.Bool
	wikiOnce  sync.Once
	wikiRefs  []MemorySourceRef
}

func memoryCatalogScope(ctx context.Context, projectID, openID string) *memoryCatalogRequest {
	if scope, ok := ctx.Value(memoryCatalogKey{}).(*memoryCatalogRequest); ok &&
		scope.projectID == projectID && scope.openID == openID {
		return scope
	}
	return &memoryCatalogRequest{}
}

func (s *MemoryService) searchMemory(ctx context.Context, gateway knowledge.Searcher, who Actor, feature MemoryFeature, scope MemoryReuseScope, query knowledge.Query, bounded bool) (knowledge.Result, error) {
	request := &memoryCatalogRequest{projectID: s.projectID, openID: who.OpenID, scope: scope}
	types := make([]knowledge.SourceType, 0, len(scope.SourceTypes))
	for _, kind := range scope.SourceTypes {
		types = append(types, knowledge.SourceType(kind))
	}
	result, err := gateway.AuthorizedSearch(context.WithValue(ctx, memoryCatalogKey{}, request), s.projectID, who.OpenID,
		knowledge.Scope{Feature: string(feature), SourceIDs: scope.SourceIDs, SourceTypes: types, FirstPageOnly: bounded}, query)
	if err == nil && request.partial.Load() {
		result.Coverage = knowledge.CoveragePartial
	}
	return result, err
}
