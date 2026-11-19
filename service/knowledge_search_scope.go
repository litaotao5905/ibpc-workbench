package service

import (
	"context"
	"slices"
	"strings"

	"ibpc-workbench/knowledge"
)

const knowledgeDiscoveryLimit = 8

var _ knowledge.ScopedAuthority = memoryKnowledgeAuthority{}

// CandidateSources filters local project bindings. The integrated authority
// still verifies selected sources with its live Snapshot and Citations methods.
func (a memoryKnowledgeAuthority) CandidateSources(ctx context.Context, projectID, openID string, scope knowledge.Scope) (knowledge.CandidateCatalog, error) {
	lists, err := a.knowledgeAuthority.Sources(ctx, projectID, openID)
	if err != nil {
		return knowledge.CandidateCatalog{}, err
	}
	var catalog knowledge.CandidateCatalog
	for _, source := range lists {
		if scope.Includes(source.Source) {
			catalog.Sources = append(catalog.Sources, source)
		}
	}
	if len(scope.SourceTypes) == 0 || slices.ContainsFunc(scope.SourceTypes, func(kind knowledge.SourceType) bool { return kind != knowledge.SourceList }) {
		catalogScope := scope
		if len(scope.SourceTypes) == 0 && len(scope.SourceIDs) == 0 {
			catalogScope.SourceTypes = []knowledge.SourceType{knowledge.SourceType(MemoryWiki), knowledge.SourceType(MemoryDocx), knowledge.SourceType(MemoryBackground)}
			catalog.Limited = a.service.ProjectChatID() != ""
		}
		refs, partial, err := a.service.MemorySourceCatalogScoped(ctx, a.actor(openID), MemoryManageFeature, catalogScope)
		if err != nil {
			return knowledge.CandidateCatalog{}, knowledge.ErrAccessDenied
		}
		// Catalog incompleteness is never represented as exhaustive knowledge.
		// Filtering happens before Wiki traversal or conversation enumeration.
		catalog.Limited = catalog.Limited || partial
		for _, ref := range refs {
			if ref.Kind == MemoryList {
				continue
			}
			source := knowledge.Source{
				ProjectID: projectID, OpenID: openID, SourceID: ref.SourceID, Type: knowledge.SourceType(ref.Kind),
			}
			if !scope.Includes(source) {
				continue
			}
			catalog.Sources = append(catalog.Sources, knowledge.SourceRef{Source: source, Binding: knowledgeDigest(ref)})
		}
	}
	if len(scope.SourceIDs) == 0 && len(catalog.Sources) > knowledgeDiscoveryLimit {
		// Keep the list bindings first, then choose by stable type and ID.
		slices.SortStableFunc(catalog.Sources, func(a, b knowledge.SourceRef) int {
			if (a.Type == knowledge.SourceList) != (b.Type == knowledge.SourceList) {
				if a.Type == knowledge.SourceList {
					return -1
				}
				return 1
			}
			if a.Type != b.Type {
				return strings.Compare(string(a.Type), string(b.Type))
			}
			return strings.Compare(a.SourceID, b.SourceID)
		})
		catalog.Sources = catalog.Sources[:knowledgeDiscoveryLimit]
		catalog.Limited = true
	}
	return catalog, nil
}
