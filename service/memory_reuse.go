package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"ibpc-workbench/knowledge"
)

const (
	memoryMaxReuseLimit    = 20
	memoryReuseSourceLimit = 24
	memoryReuseBudget      = 5 * time.Second
	memoryDiscoveryBudget  = 900 * time.Millisecond
	memoryReuseAuthRecheck = 650 * time.Millisecond
)

func memoryReuseFeature(feature MemoryFeature) bool {
	return feature == MemoryInsightFeature || feature == MemoryConfigFeature
}

// Reuse checks confirmed memory dependencies before attempting knowledge
// discovery. Each dependency is tied to the current viewer's source projection.
func (s *MemoryService) Reuse(ctx context.Context, who Actor, feature MemoryFeature, query string, limit int) (MemoryReuseResult, error) {
	if !memoryReuseFeature(feature) || len(query) > 512 || limit < 0 || limit > memoryMaxReuseLimit {
		return MemoryReuseResult{}, ErrMemoryInvalid
	}
	if err := s.authorize(who, feature, false); err != nil {
		return MemoryReuseResult{}, err
	}
	gateway, err := s.authorizedGateway()
	if err != nil {
		return MemoryReuseResult{}, err
	}
	if limit == 0 {
		limit = 10
	}
	query = strings.TrimSpace(query)
	work, cancel := context.WithTimeout(ctx, memoryReuseBudget)
	defer cancel()

	live, liveGateway := gateway.(memoryKnowledgeGateway)
	var grant string
	if liveGateway {
		grant, err = live.authorizeReuse(work, s.projectID, who, feature)
		if err != nil {
			return MemoryReuseResult{}, err
		}
	}

	data, err := s.read()
	if err != nil {
		return MemoryReuseResult{}, err
	}
	out := MemoryReuseResult{
		Knowledge: []MemoryEvidence{}, Trusted: []TrustedMemory{}, KnowledgeCoverage: knowledge.CoveragePartial,
	}
	candidates := s.trustedReuseCandidates(work, who, data, query)
	matched, proved, unverified, stale, err := s.verifyTrustedReuse(work, who, feature, gateway, candidates, limit)
	if err != nil {
		return MemoryReuseResult{}, err
	}
	out.SourcesUnverified = unverified

	// A successful live lookup already rechecks source access and version.
	// On a miss, run a separate, short discovery of the non-Wiki sources.
	// Other gateway implementations use the final shared proof for both
	// discovery hits and their already-previewed dependencies.
	if !liveGateway || len(matched) == 0 {
		hits, coverage, unverified := s.discoverReuse(work, who, feature, gateway, query, limit, liveGateway)
		out.KnowledgeCoverage = coverage
		hitRefs, hitVersions, partial := s.selectHits(hits, limit)
		out.SourcesUnverified = out.SourcesUnverified || partial || unverified
		refs := append([]MemorySourceRef(nil), hitRefs...)
		for _, item := range matched {
			for _, dep := range item.Dependencies {
				refs = append(refs, dep.MemorySourceRef)
			}
		}
		budget := memoryReuseSourceLimit
		proved, err = s.proveSources(work, who, feature, gateway, refs, liveGateway, &budget)
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return MemoryReuseResult{}, err
		}
		for _, ref := range hitRefs {
			evidence, ok := proved[ref]
			if !ok || evidence.Version != hitVersions[ref] {
				out.SourcesUnverified = true
				continue
			}
			out.Knowledge = append(out.Knowledge, evidence)
		}
	}

	if liveGateway && (out.SourcesUnverified || len(matched) == 0 && out.KnowledgeCoverage != knowledge.CoverageComplete) {
		// The search gateway may collapse inaccessible results into partial
		// coverage. Check the current token to distinguish an OAuth failure.
		authCtx, cancel := context.WithTimeout(ctx, memoryReuseAuthRecheck)
		current, err := live.authorizeReuse(authCtx, s.projectID, who, feature)
		cancel()
		if err != nil {
			return MemoryReuseResult{}, err
		}
		if current != grant {
			return MemoryReuseResult{}, ErrMemoryDenied
		}
	}

	err = s.update(ctx, who, feature, false, func(data *memoryDiskState) error {
		if liveGateway {
			current, err := live.authority.Authorize(ctx, s.projectID, who.OpenID, string(feature))
			if err != nil || current != grant {
				return ErrMemoryDenied
			}
		}
		for _, item := range stale {
			prev, ok := data.Project[item.ID]
			if !ok || prev.Version != item.Version || prev.Status != MemoryTrusted {
				continue
			}
			prev.Status, prev.UpdatedAt = MemoryNeedsReview, s.now()
			data.Project[item.ID] = prev
			out.Failure = QueryVersionChanged
			s.audit(data, who, feature, MemoryAuditEvent{Action: "needs_review", MemoryID: prev.ID, Version: prev.Version})
		}
		for _, item := range currentProjectItems(*data, matched) {
			if !memoryDependenciesMatch(item.Dependencies, proved) {
				out.SourcesUnverified = true
				continue
			}
			out.Trusted = append(out.Trusted, TrustedMemory{
				ID: item.ID, Version: item.Version, Kind: item.Kind, Text: item.Text, Dependencies: item.Dependencies,
			})
		}
		out.Partial = out.KnowledgeCoverage != knowledge.CoverageComplete || out.SourcesUnverified
		s.audit(data, who, feature, MemoryAuditEvent{Action: "reuse", ResultCount: len(out.Knowledge) + len(out.Trusted), Partial: out.Partial})
		return nil
	})
	if err != nil {
		return MemoryReuseResult{}, err
	}
	return out, nil
}

// trustedReuseCandidates ranks only the current project's confirmed memory
// text. Ranking is not an access grant: verifyTrustedReuse must still validate
// every selected dependency against the current viewer's live permissions.
func (s *MemoryService) trustedReuseCandidates(ctx context.Context, who Actor, data memoryDiskState, query string) []ProjectMemory {
	ordered := s.projectItems(data) // newest first; ties retain that order
	textCandidates := make([]knowledge.TrustedMemoryCandidate, 0, len(ordered))
	byID := make(map[string]ProjectMemory, len(ordered))
	for _, item := range ordered {
		if ctx.Err() != nil {
			return nil
		}
		if item.Status != MemoryTrusted || !validMemoryDependencies(item.Dependencies) ||
			!s.contentSafe(ctx, who, item.Text) {
			continue
		}
		textCandidates = append(textCandidates, knowledge.TrustedMemoryCandidate{
			ProjectID: s.projectID, ID: item.ID, Text: item.Text,
		})
		byID[item.ID] = item
	}
	ranked, err := knowledge.RankTrustedMemory(ctx, s.projectID, query, textCandidates, memoryMaxReuseLimit)
	if err != nil {
		return nil // no unverified or unmatched text may be returned
	}
	candidates := make([]ProjectMemory, 0, len(ranked.Hits))
	for _, hit := range ranked.Hits {
		if item, ok := byID[hit.ID]; ok {
			candidates = append(candidates, item)
		}
	}
	return candidates
}

// Check another batch only when an unavailable dependency leaves room in the
// result. Each attempt is scoped to the current reuse request.
func (s *MemoryService) verifyTrustedReuse(ctx context.Context, who Actor, feature MemoryFeature, gateway knowledge.Searcher, candidates []ProjectMemory, limit int) ([]ProjectMemory, map[MemorySourceRef]MemoryEvidence, bool, []ProjectMemory, error) {
	_, live := gateway.(memoryKnowledgeGateway)
	budget := memoryReuseSourceLimit
	matched := make([]ProjectMemory, 0, limit)
	proved := make(map[MemorySourceRef]MemoryEvidence)
	attempted := make(map[MemorySourceRef]bool)
	var stale []ProjectMemory
	unverified := false
	for len(candidates) > 0 && len(matched) < limit {
		count := min(len(candidates), limit-len(matched))
		batch := candidates[:count]
		candidates = candidates[count:]
		var refs []MemorySourceRef
		for _, item := range batch {
			for _, dep := range item.Dependencies {
				if ref := dep.MemorySourceRef; !attempted[ref] {
					refs = append(refs, ref)
					attempted[ref] = true
				}
			}
		}
		fresh, err := s.proveSources(ctx, who, feature, gateway, refs, live, &budget)
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, false, nil, err
		}
		for ref, evidence := range fresh {
			proved[ref] = evidence
		}
		for _, item := range batch {
			if memoryDependenciesMatch(item.Dependencies, proved) {
				matched = append(matched, item)
			} else {
				unverified = true
				if memoryVersionChanged(item, proved) && memoryStillCovers(item.Text, item.Dependencies, proved) {
					stale = append(stale, item)
				}
			}
		}
	}
	return matched, proved, unverified, stale, nil
}

func memoryStillCovers(text string, deps []MemoryDependency, proved map[MemorySourceRef]MemoryEvidence) bool {
	excerpts := make([]string, 0, len(deps))
	for _, dep := range deps {
		got, ok := proved[dep.MemorySourceRef]
		if !ok {
			return false
		}
		excerpts = append(excerpts, strings.TrimSpace(got.Text))
	}
	return memoryExcerptsMatch(text, excerpts)
}

func memoryVersionChanged(item ProjectMemory, proved map[MemorySourceRef]MemoryEvidence) bool {
	if len(item.Dependencies) == 0 {
		return false
	}
	changed := false
	for _, dep := range item.Dependencies {
		got, ok := proved[dep.MemorySourceRef]
		if !ok {
			return false
		}
		if got.Version != dep.Version {
			changed = true
		}
	}
	return changed
}

func (s *MemoryService) discoverReuse(ctx context.Context, who Actor, feature MemoryFeature, gateway knowledge.Searcher, query string, limit int, liveGateway bool) ([]MemoryEvidence, knowledge.Coverage, bool) {
	ctx, cancel := context.WithTimeout(ctx, memoryDiscoveryBudget)
	defer cancel()
	scope := knowledge.Scope{Feature: string(feature)}
	if liveGateway {
		scope.SourceTypes = []knowledge.SourceType{knowledge.SourceList, knowledge.SourceType(MemoryDocx), knowledge.SourceType(MemoryBackground)}
		scope.FirstPageOnly = true
	}
	result, err := gateway.AuthorizedSearch(ctx, s.projectID, who.OpenID, scope, knowledge.Query{Text: query, Limit: limit})
	if ctx.Err() != nil {
		return nil, knowledge.CoveragePartial, false
	}
	if err != nil {
		return nil, knowledge.CoveragePartial, errors.Is(err, knowledge.ErrAccessDenied)
	}
	coverage := knowledge.CoveragePartial
	if result.Coverage == knowledge.CoverageComplete && (!liveGateway || !gateway.(memoryKnowledgeGateway).additionalDiscoverySources()) {
		coverage = knowledge.CoverageComplete
	}
	hits := make([]MemoryEvidence, 0, len(result.Hits))
	for _, hit := range result.Hits {
		if evidence, ok := s.mapEvidence(who, hit); ok {
			hits = append(hits, evidence)
		} else {
			coverage = knowledge.CoveragePartial
			result.Unverified = true
		}
	}
	return hits, coverage, result.Unverified
}

func (s *MemoryService) selectHits(hits []MemoryEvidence, limit int) ([]MemorySourceRef, map[MemorySourceRef]string, bool) {
	refs := make([]MemorySourceRef, 0)
	versions := make(map[MemorySourceRef]string)
	partial := false
	for _, hit := range hits {
		ref := hit.MemorySourceRef
		if hit.ProjectID != s.projectID || !validMemoryRef(ref) || !safeMemoryID(hit.Version) {
			partial = true
			continue
		}
		if version, duplicate := versions[ref]; duplicate {
			if version != hit.Version {
				versions[ref] = ""
				partial = true
			}
			continue
		}
		refs = append(refs, ref)
		versions[ref] = hit.Version
		if len(refs) == limit {
			break
		}
	}
	return refs, versions, partial
}
