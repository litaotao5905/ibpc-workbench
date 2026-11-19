package service

import (
    "context"
    "errors"
    "strings"
    "time"

    "ibpc-workbench/feishu"
    "ibpc-workbench/knowledge"
    "ibpc-workbench/storage"
)

// NewMemoryKnowledgeSearcher extends A's viewer-scoped list index with
// D's live project-document, Wiki, background and conversation adapters.
// It does not index a resource until it has verified the current viewer's
// source access, and re-reads the resource before returning evidence.
func (s *WorkbenchService) NewMemoryKnowledgeSearcher() knowledge.Searcher {
    projectID := s.projectID
    if projectID == "" {
        projectID = "default"
    }
    base := knowledgeAuthority{s, projectID, MemoryKnowledgeFeature}
    authority := memoryKnowledgeAuthority{knowledgeAuthority: base}
    return memoryKnowledgeGateway{Searcher: knowledge.NewSearcher(authority, storage.NewKnowledgeIndex()), authority: authority}
}

type memoryKnowledgeAuthority struct {
    knowledgeAuthority
}

func (a memoryKnowledgeAuthority) actor(openID string) Actor {
    return ActorFromUser(a.service.accountStore.UserByOpenID(openID))
}

func (a memoryKnowledgeAuthority) Sources(ctx context.Context, projectID, openID string) ([]knowledge.SourceRef, error) {
    lists, err := a.knowledgeAuthority.Sources(ctx, projectID, openID)
    if err != nil {
        return nil, err
    }
    // Source cataloging is scoped to project-memory. The caller-specific
    // feature (insights / config / project-memory) is checked separately
    // by Authorize on every search, before and after source reads.
    who := a.actor(openID)
    refs, err := a.service.MemorySourceCatalog(ctx, who, MemoryManageFeature)
    if err != nil {
        return nil, knowledge.ErrAccessDenied
    }
    for _, ref := range refs {
        if ref.Kind == MemoryList {
            continue
        }
        // The catalog lists project bindings, not permissions. A successful
        // live personal-token read is required before the source can appear
        // in the authorized catalog returned to the knowledge engine.
        if _, err := a.service.ReadMemorySource(ctx, who, MemoryManageFeature, ref); err != nil {
            continue
        }
        lists = append(lists, knowledge.SourceRef{
            Source: knowledge.Source{ProjectID: projectID, OpenID: openID, SourceID: ref.SourceID, Type: knowledge.SourceType(ref.Kind)},
            Binding: knowledgeDigest(ref),
        })
    }
    return lists, nil
}

func (a memoryKnowledgeAuthority) sourceRef(ctx context.Context, source knowledge.SourceRef) (MemorySourceRef, error) {
    if ctx.Err() != nil || source.ProjectID != a.projectID || source.OpenID == "" || source.Type == knowledge.SourceList {
        return MemorySourceRef{}, knowledge.ErrAccessDenied
    }
    who := a.actor(source.OpenID)
    refs, _, err := a.service.MemorySourceCatalogScoped(ctx, who, MemoryManageFeature, knowledge.Scope{
        SourceIDs: []string{source.SourceID}, SourceTypes: []knowledge.SourceType{source.Type},
    })
    if err != nil {
        return MemorySourceRef{}, knowledge.ErrAccessDenied
    }
    for _, ref := range refs {
        if source.SourceID == ref.SourceID && source.Type == knowledge.SourceType(ref.Kind) && source.Binding == knowledgeDigest(ref) {
            return ref, nil
        }
    }
    return MemorySourceRef{}, knowledge.ErrAccessDenied
}

func (a memoryKnowledgeAuthority) liveChunk(ctx context.Context, source knowledge.SourceRef) (knowledge.Chunk, error) {
    ref, err := a.sourceRef(ctx, source)
    if err != nil {
        return knowledge.Chunk{}, err
    }
    hit, err := a.service.ReadMemorySource(ctx, a.actor(source.OpenID), MemoryManageFeature, ref)
    if err != nil || hit.Source != source.Source || hit.Invalid || hit.RecordID == "" || hit.Version.Digest == "" || hit.URL == "" {
        return knowledge.Chunk{}, knowledge.ErrAccessDenied
    }
    return hit, nil
}

func (a memoryKnowledgeAuthority) Snapshot(ctx context.Context, source knowledge.SourceRef, firstPageOnly bool) (knowledge.Snapshot, error) {
    if source.Type == knowledge.SourceList {
        return a.knowledgeAuthority.Snapshot(ctx, source, firstPageOnly)
    }
    hit, err := a.liveChunk(ctx, source)
    if err != nil {
        return knowledge.Snapshot{}, err
    }
    grant, err := a.knowledgeAuthority.Authorize(ctx, source.ProjectID, source.OpenID, string(MemoryManageFeature))
    if err != nil || grant == "" {
        return knowledge.Snapshot{}, knowledge.ErrAccessDenied
    }
    version := knowledge.Version{Digest: knowledgeDigest(struct {
        Data string
        Fields map[string]string
    }{hit.Version.Digest, hit.Fields})}
    return knowledge.Snapshot{
        ACL: knowledge.ACL{Source: source.Source, Proof: knowledgeDigest(struct {
            Grant string
            Binding string
        }{grant, source.Binding}), CheckedAt: time.Now().UTC()},
        State: knowledge.SyncState{Source: source.Source, Coverage: knowledge.CoverageComplete, Version: version, SyncedAt: time.Now().UTC()},
        FieldDigest: knowledgeDigest([]string{"text"}),
        Chunks: []knowledge.Chunk{hit},
    }, nil
}

func (a memoryKnowledgeAuthority) Citations(ctx context.Context, source knowledge.SourceRef, ids []string) (map[string]string, error) {
    if source.Type == knowledge.SourceList {
        return a.knowledgeAuthority.Citations(ctx, source, ids)
    }
    hit, err := a.liveChunk(ctx, source)
    if err != nil {
        return nil, err
    }
    if len(ids) != 1 || ids[0] != hit.RecordID {
        return nil, knowledge.ErrAccessDenied
    }
    return map[string]string{hit.RecordID: hit.URL}, nil
}

// ReadMemoryListRecords verifies only the requested record IDs in a Bitable list
// with the viewer's personal Feishu token, preserving identical version digests
// to full snapshot scans while avoiding full-table reads.
func (s *WorkbenchService) ReadMemoryListRecords(ctx context.Context, who Actor, feature MemoryFeature, listID string, recordIDs []string) ([]knowledge.Chunk, error) {
    mem := s.Memory()
    if ctx.Err() != nil || mem.screen == nil || s.cfg.Snapshot().Server.Mock ||
        mem.authorize(who, feature, false) != nil || len(recordIDs) == 0 || len(recordIDs) > 100 {
        return nil, ErrMemoryUnverified
    }
    def := s.GetListDef(listID)
    auth := s.accountStore.GetUserAuthByOpenID(who.OpenID)
    if def == nil || def.AppToken == "" || def.TableID == "" ||
        auth == nil || auth.OpenID != who.OpenID || (auth.AccessToken == "" && auth.RefreshToken == "") {
        return nil, ErrMemoryUnverified
    }
    defDigest := knowledgeDigest(def)
    authProof := viewerScopeAuthFingerprint(auth)
    bitable := feishu.NewBitableService(s.client.CloneForMemoryActor(ctx, auth), s.cfg)
    cache, citations, err := bitable.FetchKnowledgeListRecords(ctx, def.AppToken, def.TableID, recordIDs)
    if memoryOAuthFailed(ctx, err) {
        return nil, errors.Join(ErrMemoryUnverified, ErrMemoryOAuth)
    }
    if err != nil || cache == nil || cache.Fields == nil {
        return nil, ErrMemoryUnverified
    }
    afterDef := s.GetListDef(listID)
    afterAuth := s.accountStore.GetUserAuthByOpenID(who.OpenID)
    if ctx.Err() != nil || afterDef == nil || knowledgeDigest(afterDef) != defDigest ||
        afterAuth == nil || viewerScopeAuthFingerprint(afterAuth) != authProof ||
        mem.authorize(who, feature, false) != nil {
        return nil, ErrMemoryUnverified
    }
    source := knowledge.Source{ProjectID: mem.projectID, OpenID: who.OpenID, SourceID: listID, Type: knowledge.SourceList}
    snap, err := buildKnowledgeSnapshot(source, def, cache, authProof)
    if err != nil {
        return nil, ErrMemoryUnverified
    }
    chunks := make([]knowledge.Chunk, 0, len(snap.Chunks))
    for _, chunk := range snap.Chunks {
        if chunk.Invalid || chunk.RecordID == "" || chunk.Version.Digest == "" {
            continue
        }
        link := citations[chunk.RecordID]
        if !feishu.IsFeishuRecordURL(link) {
            continue
        }
        chunk.URL = link
        chunks = append(chunks, chunk)
    }
    return chunks, nil
}

 
// ConservativeMemoryContentScreen is an additional deny-by-pattern gate on top
// of memorySensitive. This is a minimum safeguard, not a DLP certification.
// Production enablement still requires a reviewed enterprise content policy.
func ConservativeMemoryContentScreen(ctx context.Context, projectID, openID, text string) (bool, error) {
    if ctx.Err() != nil || projectID == "" || openID == "" || len(text) == 0 || len(text) > 32000 {
        return false, nil
    }
    if memorySensitive.MatchString(text) {
        return false, nil
    }
    for _, marker := range []string{"【机密】", "【保密】", "仅限个人", "严格保密", "禁止传播", "BEGIN OPENSSH PRIVATE KEY", "BEGIN RSA PRIVATE KEY"} {
        if strings.Contains(text, marker) {
            return false, nil
        }
    }
    return true, nil
}
