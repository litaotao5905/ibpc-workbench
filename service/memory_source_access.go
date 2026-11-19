package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
)

func memoryDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *MemoryService) mapEvidence(who Actor, hit knowledge.Chunk) (MemoryEvidence, bool) {
	kind := MemorySourceKind(hit.Type)
	ref := MemorySourceRef{Kind: kind, SourceID: hit.SourceID, RecordID: hit.RecordID}
	switch kind {
	case MemoryDocx, MemoryWiki, MemoryBackground:
		if hit.RecordID != hit.SourceID {
			return MemoryEvidence{}, false
		}
		ref.RecordID = ""
	}
	if hit.ProjectID != s.projectID || hit.OpenID != who.OpenID || hit.Invalid || !validMemoryRef(ref) || hit.Version.Digest == "" {
		return MemoryEvidence{}, false
	}

	// Bind the dependency to exactly the field projection this actor can see.
	// A user missing any field of the original evidence cannot read its summary.
	data, err := json.Marshal(struct {
		Version knowledge.Version
		Fields  map[string]string
	}{Version: hit.Version, Fields: hit.Fields})
	if err != nil {
		return MemoryEvidence{}, false
	}
	text := hit.Fields["text"]
	if kind == MemoryList {
		names := make([]string, 0, len(hit.Fields))
		for name := range hit.Fields {
			names = append(names, name)
		}
		sort.Strings(names)
		var fields []string
		for _, name := range names {
			if value := strings.TrimSpace(hit.Fields[name]); value != "" {
				fields = append(fields, name+"："+value)
			}
		}
		text = strings.Join(fields, "\n")
	}
	return MemoryEvidence{
		ProjectID: hit.ProjectID, Text: text, URL: memoryCitation(hit.URL, ref),
		MemoryDependency: MemoryDependency{MemorySourceRef: ref, Version: memoryDigest(data)},
	}, true
}

func memoryCitation(raw string, ref MemorySourceRef) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return ""
	}
	if ref.Kind == MemoryBackground && u.Scheme == "" && u.Host == "" && u.Path == "/api/project-background/"+ref.SourceID {
		return u.Path
	}
	host := u.Hostname()
	if u.Scheme != "https" || u.Port() != "" || !(host == "feishu.cn" || strings.HasSuffix(host, ".feishu.cn") ||
		host == "larksuite.com" || strings.HasSuffix(host, ".larksuite.com")) {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for key, values := range q {
		if (key != "table" && key != "view" && key != "record" && key != "chatId") || len(values) != 1 || !safeMemoryID(values[0]) {
			return ""
		}
	}
	if u.EscapedPath() != u.Path {
		return ""
	}
	switch ref.Kind {
	case MemoryList:
		// A associates the opaque shared link with the exact requested record
		// when it fetches live citations. Its slug need not equal RecordID.
		if token, ok := strings.CutPrefix(u.Path, "/record/"); ok && safeMemoryID(token) && len(q) == 0 && feishu.IsFeishuRecordURL(raw) {
			return u.String()
		}
		if token, ok := strings.CutPrefix(u.Path, "/base/"); !ok || !safeMemoryID(token) || q.Get("record") != ref.RecordID {
			return ""
		}
	case MemoryDocx, MemoryWiki:
		if u.Path != "/"+string(ref.Kind)+"/"+ref.SourceID || len(q) != 0 {
			return ""
		}
	case MemoryConversation:
		if u.Path != "/client/chat/open" || q.Get("chatId") == "" {
			return ""
		}
	default:
		return ""
	}
	return u.String()
}

func (s *MemoryService) exactSources(ctx context.Context, who Actor, feature MemoryFeature, refs []MemorySourceRef) (map[MemorySourceRef]MemoryEvidence, error) {
	gateway, err := s.authorizedGateway()
	if err != nil {
		return nil, err
	}
	budget := len(refs)
	verified, err := s.proveSources(ctx, who, feature, gateway, refs, false, &budget)
	if err != nil {
		if errors.Is(err, ErrMemoryOAuth) {
			return nil, ErrMemoryOAuth
		}
		return nil, ErrMemoryUnverified
	}
	return verified, nil
}

// proveSources groups list records by list so live callers batch-verify only
// the needed record IDs via ReadMemoryListRecords instead of scanning full tables.
func (s *MemoryService) proveSources(ctx context.Context, who Actor, feature MemoryFeature, gateway knowledge.Searcher, refs []MemorySourceRef, direct bool, budget *int) (map[MemorySourceRef]MemoryEvidence, error) {
	live, _ := gateway.(memoryKnowledgeGateway)
	requested := make(map[MemorySourceRef]bool, len(refs))
	groups := make(map[MemorySourceRef][]MemorySourceRef)
	sources := make([]MemorySourceRef, 0, len(refs))
	for _, ref := range refs {
		if !validMemoryRef(ref) {
			return nil, ErrMemoryUnverified
		}
		if requested[ref] {
			continue
		}
		requested[ref] = true
		key := ref
		if !direct || ref.Kind == MemoryList {
			key.RecordID = ""
		}
		if _, ok := groups[key]; !ok {
			sources = append(sources, key)
		}
		groups[key] = append(groups[key], ref)
	}
	verified := make(map[MemorySourceRef]MemoryEvidence, len(refs))
	for _, source := range sources[:min(len(sources), *budget)] {
		if err := ctx.Err(); err != nil {
			return verified, err
		}
		(*budget)--
		if direct && source.Kind != MemoryList {
			hit, err := live.authority.service.ReadMemorySource(ctx, who, feature, source)
			if errors.Is(err, ErrMemoryOAuth) {
				return nil, ErrMemoryOAuth
			}
			if evidence, ok := s.mapEvidence(who, hit); err == nil && ok && evidence.MemorySourceRef == source {
				verified[source] = evidence
			}
			continue
		}
		var hits []knowledge.Chunk
		if direct && source.Kind == MemoryList {
			recordIDs := make([]string, 0, len(groups[source]))
			for _, ref := range groups[source] {
				recordIDs = append(recordIDs, ref.RecordID)
			}
			liveHits, err := live.authority.service.ReadMemoryListRecords(ctx, who, feature, source.SourceID, recordIDs)
			if errors.Is(err, ErrMemoryOAuth) {
				return nil, ErrMemoryOAuth
			}
			if err != nil {
				continue
			}
			hits = liveHits
		} else {
			result, err := gateway.AuthorizedSearch(ctx, s.projectID, who.OpenID,
				knowledge.Scope{Feature: string(feature), SourceIDs: []string{source.SourceID}, SourceTypes: []knowledge.SourceType{knowledge.SourceType(source.Kind)}},
				knowledge.Query{Limit: 100})
			if err != nil {
				continue
			}
			hits = result.Hits
		}
		found := make(map[MemorySourceRef]MemoryEvidence)
		duplicates := make(map[MemorySourceRef]bool)
		for _, hit := range hits {
			evidence, ok := s.mapEvidence(who, hit)
			ref := evidence.MemorySourceRef
			if !ok || ref.Kind != source.Kind || ref.SourceID != source.SourceID || !requested[ref] {
				continue
			}
			if _, ok := found[ref]; ok {
				duplicates[ref] = true
			}
			found[ref] = evidence
		}
		for _, ref := range groups[source] {
			if evidence, ok := found[ref]; ok && !duplicates[ref] && s.contentSafe(ctx, who, evidence.Text) {
				verified[ref] = evidence
			}
		}
	}
	return verified, ctx.Err()
}

func (s *MemoryService) verifyDependencies(ctx context.Context, who Actor, feature MemoryFeature, deps []MemoryDependency) bool {
	return s.memoryDependencyProof(ctx, who, feature, deps) != nil
}

func (s *MemoryService) memoryDependencyProof(ctx context.Context, who Actor, feature MemoryFeature, deps []MemoryDependency) map[MemorySourceRef]MemoryEvidence {
	if !validMemoryDependencies(deps) {
		return nil
	}
	refs := make([]MemorySourceRef, 0, len(deps))
	for _, dep := range deps {
		refs = append(refs, dep.MemorySourceRef)
	}
	verified, err := s.exactSources(ctx, who, feature, refs)
	if err != nil || !memoryDependenciesMatch(deps, verified) {
		return nil
	}
	return verified
}

func validMemoryDependencies(deps []MemoryDependency) bool {
	if len(deps) == 0 || len(deps) > memoryMaxDependencies {
		return false
	}
	for _, dep := range deps {
		if !validMemoryRef(dep.MemorySourceRef) || !safeMemoryID(dep.Version) {
			return false
		}
	}
	return true
}

func memoryDependenciesMatch(deps []MemoryDependency, verified map[MemorySourceRef]MemoryEvidence) bool {
	if len(deps) == 0 || len(deps) > memoryMaxDependencies {
		return false
	}
	for _, dep := range deps {
		got, ok := verified[dep.MemorySourceRef]
		if !ok || got.Version != dep.Version {
			return false
		}
	}
	return true
}
