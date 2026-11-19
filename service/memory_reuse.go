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
	out := MemoryReuseResult{Knowledge: []MemoryEvidence{}, Trusted: []TrustedMemory{}}
	var hits []MemoryEvidence
	result, err := gateway.AuthorizedSearch(ctx, s.projectID, who.OpenID, knowledge.Scope{Feature: string(feature)}, knowledge.Query{Text: query, Limit: limit})
	if err != nil {
		out.Partial = true
	} else {
		hits = make([]MemoryEvidence, 0, len(result.Hits))
		for _, hit := range result.Hits {
			if evidence, ok := s.mapEvidence(who, hit); ok {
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
	queryLower := strings.ToLower(query)
	items := s.projectItems(data)
	for len(items) > 0 && len(matched) < limit {
		var candidates []ProjectMemory
		var refs []MemorySourceRef
		for len(items) > 0 && len(candidates) < limit-len(matched) {
			if ctx.Err() != nil {
				return MemoryReuseResult{}, ctx.Err()
			}
			item := items[0]
			items = items[1:]
			if item.Status != MemoryTrusted || !strings.Contains(strings.ToLower(item.Text), queryLower) ||
				!validMemoryDependencies(item.Dependencies) || !s.contentSafe(ctx, who, item.Text) {
				continue
			}
			candidates = append(candidates, item)
			for _, dep := range item.Dependencies {
				refs = append(refs, dep.MemorySourceRef)
			}
		}
		if len(candidates) == 0 {
			break
		}
		// Candidates sharing a source use one scoped lookup in this batch.
		// A final lookup still rechecks access before any evidence is returned.
		preview, err := s.exactSources(ctx, who, feature, refs)
		if err != nil {
			return MemoryReuseResult{}, err
		}
		for _, item := range candidates {
			if memoryDependenciesMatch(item.Dependencies, preview) {
				matched = append(matched, item)
			} else {
				out.Partial = true
			}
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
