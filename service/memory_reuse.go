package service

import (
	"context"
	"strings"

	"ibpc-workbench/knowledge"
)

const memoryMaxReuseLimit = 20

func memoryReuseFeature(feature MemoryFeature) bool {
	return feature == MemoryInsightFeature || feature == MemoryConfigFeature
}

// Reuse returns authorized evidence and trusted project memories for an
// explicitly chosen platform feature. Candidate and personal text are excluded.
func (s *MemoryService) Reuse(ctx context.Context, who Actor, feature MemoryFeature, query string, limit int) (MemoryReuseResult, error) {
	return s.ReuseScoped(ctx, who, feature, query, limit, MemoryReuseScope{})
}

func (s *MemoryService) ReuseScoped(ctx context.Context, who Actor, feature MemoryFeature, query string, limit int, scope MemoryReuseScope) (MemoryReuseResult, error) {
	if !memoryReuseFeature(feature) || len(query) > 512 || limit < 0 || limit > memoryMaxReuseLimit || !scope.valid() {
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
	out := MemoryReuseResult{Knowledge: []MemoryEvidence{}, Trusted: []TrustedMemory{}}
	var hits []MemoryEvidence
	result, err := s.searchMemory(ctx, gateway, who, feature, scope, knowledge.Query{Text: query, Limit: limit}, len(scope.SourceIDs) == 0)
	if err != nil {
		out.Partial = true
	} else {
		hits = make([]MemoryEvidence, 0, len(result.Hits))
		for _, hit := range result.Hits {
			if evidence, ok := s.mapEvidence(who, hit); ok && scope.allows(evidence.MemorySourceRef) {
				hits = append(hits, evidence)
			} else {
				out.Partial = true
			}
		}
		out.Partial = out.Partial || result.Coverage != knowledge.CoverageComplete
	}
	data, err := s.read()
	if err != nil {
		return MemoryReuseResult{}, err
	}
	var matched []ProjectMemory
	for _, item := range s.projectItems(data) {
		if ctx.Err() != nil {
			return MemoryReuseResult{}, ctx.Err()
		}
		if item.Status != MemoryTrusted || !strings.Contains(strings.ToLower(item.Text), strings.ToLower(query)) {
			continue
		}
		if reuseDependenciesInScope(item.Dependencies, scope) && s.contentSafe(ctx, who, item.Text) && s.verifyDependencies(ctx, who, feature, item.Dependencies) {
			matched = append(matched, item)
		}
		if len(matched) == limit {
			break
		}
	}
	hitRefs, hitVersions, partial := s.selectHits(hits, limit)
	out.Partial = out.Partial || partial
	refs := append([]MemorySourceRef(nil), hitRefs...)
	for _, item := range matched {
		for _, dep := range item.Dependencies {
			refs = append(refs, dep.MemorySourceRef)
		}
	}
	// Raw hits and derived text from the same source must use the same final
	// proof. A denial here also invalidates items verified earlier in this call.
	proved, err := s.exactSources(ctx, who, feature, refs)
	if err != nil {
		return MemoryReuseResult{}, err
	}
	for _, ref := range hitRefs {
		evidence, ok := proved[ref]
		if !ok || evidence.Version != hitVersions[ref] {
			out.Partial = true
			continue
		}
		out.Knowledge = append(out.Knowledge, evidence)
	}
	err = s.update(ctx, who, feature, false, func(data *memoryDiskState) error {
		for _, item := range currentProjectItems(*data, matched) {
			if !memoryDependenciesMatch(item.Dependencies, proved) {
				out.Partial = true
				continue
			}
			out.Trusted = append(out.Trusted, TrustedMemory{
				ID: item.ID, Version: item.Version, Kind: item.Kind, Text: item.Text, Dependencies: item.Dependencies,
			})
		}
		s.audit(data, who, feature, MemoryAuditEvent{Action: "reuse", ResultCount: len(out.Knowledge) + len(out.Trusted), Partial: out.Partial})
		return nil
	})
	if err != nil {
		return MemoryReuseResult{}, err
	}
	return out, nil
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

func reuseDependenciesInScope(deps []MemoryDependency, scope MemoryReuseScope) bool {
	for _, dep := range deps {
		if !scope.allows(dep.MemorySourceRef) {
			return false
		}
	}
	return len(deps) != 0
}
