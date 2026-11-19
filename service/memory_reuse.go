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
	if s.gateway == nil || s.screen == nil {
		return MemoryReuseResult{}, ErrMemoryUnavailable
	}
	if limit == 0 {
		limit = 10
	}
	query = strings.TrimSpace(query)
	out := MemoryReuseResult{Knowledge: []MemoryEvidence{}, Trusted: []TrustedMemory{}}
	var hits []MemoryEvidence
	result, err := s.gateway.AuthorizedSearch(ctx, s.projectID, who.OpenID, knowledge.Scope{Feature: string(feature)}, knowledge.Query{Text: query, Limit: limit})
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
	for _, item := range s.projectItems(data) {
		if ctx.Err() != nil {
			return MemoryReuseResult{}, ctx.Err()
		}
		if item.Status != MemoryTrusted || !strings.Contains(strings.ToLower(item.Text), strings.ToLower(query)) {
			continue
		}
		if s.contentSafe(ctx, who, item.Text) && s.verifyDependencies(ctx, who, feature, item.Dependencies) {
			matched = append(matched, item)
		}
		if len(matched) == limit {
			break
		}
	}
	var missing bool
	out.Knowledge, missing = s.recheckHits(ctx, who, feature, hits, limit)
	out.Partial = out.Partial || missing
	err = s.update(ctx, who, feature, false, func(data *memoryDiskState) error {
		for _, item := range currentProjectItems(*data, matched) {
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

func (s *MemoryService) recheckHits(ctx context.Context, who Actor, feature MemoryFeature, hits []MemoryEvidence, limit int) ([]MemoryEvidence, bool) {
	out := make([]MemoryEvidence, 0)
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
	if len(refs) == 0 {
		return out, partial
	}
	proved, err := s.exactSources(ctx, who, feature, refs)
	if err != nil {
		return out, true
	}
	for _, ref := range refs {
		evidence, ok := proved[ref]
		if !ok || evidence.Version != versions[ref] {
			partial = true
			continue
		}
		out = append(out, evidence)
	}
	return out, partial
}
