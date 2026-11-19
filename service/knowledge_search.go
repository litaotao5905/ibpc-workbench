package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

// KnowledgeFeaturePolicy evaluates the calling feature's current grant. It must
// use the supplied current project and user and deny unknown feature identifiers.
type KnowledgeFeaturePolicy func(context.Context, *model.Project, *model.WorkbenchUser, string) bool

type knowledgeAuthority struct {
	service   *WorkbenchService
	projectID string
	feature   KnowledgeFeaturePolicy
}

// NewKnowledgeSearcher binds search to this WorkbenchService's project.
// Consumers should reuse the searcher and supply their feature's server-side policy.
func (s *WorkbenchService) NewKnowledgeSearcher(feature KnowledgeFeaturePolicy) knowledge.Searcher {
	projectID := s.projectID
	if projectID == "" {
		projectID = "default"
	}
	return knowledge.NewSearcher(knowledgeAuthority{s, projectID, feature}, storage.NewKnowledgeIndex())
}

func (a knowledgeAuthority) Authorize(ctx context.Context, projectID, openID, feature string) (string, error) {
	s := a.service
	if ctx.Err() != nil || projectID != a.projectID || s.cfg.Snapshot().Server.Mock || a.feature == nil {
		return "", knowledge.ErrAccessDenied
	}
	project := s.projectStore.GetProject(projectID)
	user := s.accountStore.UserByOpenID(openID)
	auth := s.accountStore.GetUserAuthByOpenID(openID)
	if user == nil || user.OpenID != openID || !model.ValidRole(user.Role) || !CanAccessProject(project, user) ||
		auth == nil || auth.OpenID != openID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return "", knowledge.ErrAccessDenied
	}
	// Capture the grant before evaluating the feature, which receives mutable copies.
	projectUpdated, role, credential := project.UpdatedAt, user.Role, viewerScopeAuthFingerprint(auth)
	projectGrant := knowledgeDigest(struct {
		UpdatedAt  time.Time
		Admins     []string
		Members    []string
		FeatureIDs []string
		Role       string
		Auth       [32]byte
	}{projectUpdated, project.AdminIDs, project.MemberIDs, project.InsightMemberIDs, role, credential})
	if !a.feature(ctx, project, user, feature) || ctx.Err() != nil {
		return "", knowledge.ErrAccessDenied
	}
	currentProject := s.projectStore.GetProject(projectID)
	currentUser := s.accountStore.UserByOpenID(openID)
	currentAuth := s.accountStore.GetUserAuthByOpenID(openID)
	if currentProject == nil || !currentProject.UpdatedAt.Equal(projectUpdated) ||
		currentUser == nil || currentUser.Role != role || currentAuth == nil || currentAuth.OpenID != openID ||
		(currentAuth.AccessToken == "" && currentAuth.RefreshToken == "") || viewerScopeAuthFingerprint(currentAuth) != credential {
		return "", knowledge.ErrAccessDenied
	}
	return projectGrant, nil
}

func (a knowledgeAuthority) Sources(ctx context.Context, projectID, openID string) ([]knowledge.SourceRef, error) {
	if ctx.Err() != nil || projectID != a.projectID {
		return nil, knowledge.ErrAccessDenied
	}
	var sources []knowledge.SourceRef
	for _, def := range a.service.ListDefs() {
		if def.AppToken != "" && def.TableID != "" {
			sources = append(sources, knowledge.SourceRef{
				Source:  knowledge.Source{ProjectID: projectID, OpenID: openID, SourceID: def.ID, Type: knowledge.SourceList},
				Binding: knowledgeDigest(def),
			})
		}
	}
	return sources, nil
}

func (a knowledgeAuthority) Snapshot(ctx context.Context, source knowledge.SourceRef, firstPageOnly bool) (knowledge.Snapshot, error) {
	def, auth, err := a.sourceAuth(ctx, source)
	if err != nil {
		return knowledge.Snapshot{}, err
	}
	authProof := viewerScopeAuthFingerprint(auth)
	cache, err := a.bitable(ctx, auth).FetchKnowledgeList(ctx, def.AppToken, def.TableID, def.ViewID, firstPageOnly)
	if err != nil || cache == nil || cache.Fields == nil {
		return knowledge.Snapshot{}, knowledge.ErrAccessDenied
	}
	_, after, err := a.sourceAuth(ctx, source)
	if err != nil || authProof != viewerScopeAuthFingerprint(after) {
		return knowledge.Snapshot{}, knowledge.ErrAccessDenied
	}
	return buildKnowledgeSnapshot(source.Source, def, cache, authProof)
}

func (a knowledgeAuthority) Citations(ctx context.Context, source knowledge.SourceRef, recordIDs []string) (map[string]string, error) {
	def, auth, err := a.sourceAuth(ctx, source)
	if err != nil {
		return nil, err
	}
	return a.bitable(ctx, auth).FetchKnowledgeCitations(ctx, def.AppToken, def.TableID, recordIDs)
}

func (a knowledgeAuthority) sourceAuth(ctx context.Context, source knowledge.SourceRef) (*model.ListDef, *model.FeishuUserAuth, error) {
	s := a.service
	if ctx.Err() != nil || source.ProjectID != a.projectID || source.Type != knowledge.SourceList || s.cfg.Snapshot().Server.Mock {
		return nil, nil, knowledge.ErrAccessDenied
	}
	def := s.GetListDef(source.SourceID)
	auth := s.accountStore.GetUserAuthByOpenID(source.OpenID)
	if def == nil || def.AppToken == "" || def.TableID == "" || source.Binding != knowledgeDigest(def) ||
		auth == nil || auth.OpenID != source.OpenID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return nil, nil, knowledge.ErrAccessDenied
	}
	return def, auth, nil
}

func (a knowledgeAuthority) bitable(ctx context.Context, auth *model.FeishuUserAuth) *feishu.BitableService {
	// Clone with exactly the stored user's credentials, even if an HTTP guard
	// currently holds actorMu with another Feishu identity.
	s := a.service
	return feishu.NewBitableService(s.client.CloneForMemoryActor(ctx, auth), s.cfg)
}

func buildKnowledgeSnapshot(source knowledge.Source, def *model.ListDef, cache *model.ListCache, authProof [32]byte) (knowledge.Snapshot, error) {
	slices.SortFunc(cache.Fields, func(x, y model.ListField) int {
		if x.Name < y.Name {
			return -1
		}
		if x.Name > y.Name {
			return 1
		}
		return 0
	})
	allowed := make(map[string]bool, len(cache.Fields))
	for _, field := range cache.Fields {
		if field.Name == "" || allowed[field.Name] {
			return knowledge.Snapshot{}, knowledge.ErrAccessDenied
		}
		allowed[field.Name] = true
	}
	fieldDigest := knowledgeDigest(cache.Fields)
	proof := knowledgeDigest(struct {
		Auth     [32]byte
		Identity string
		URL      string
	}{authProof, viewerScopeSource(def), def.SourceURL})
	state := knowledge.SyncState{Source: source, Coverage: knowledge.CoverageComplete, SyncedAt: cache.LastSyncedAt}
	if cache.Partial {
		state.Coverage = knowledge.CoveragePartial
	}
	if cache.Revision > 0 {
		state.Version.Revision = strconv.FormatInt(cache.Revision, 10)
	}
	chunks := make([]knowledge.Chunk, 0, len(cache.Records))
	digests := make(map[string]string, len(cache.Records))
	for _, record := range cache.Records {
		if _, duplicate := digests[record.RecordID]; duplicate || record.RecordID == "" {
			return knowledge.Snapshot{}, knowledge.ErrAccessDenied
		}
		fields := make(map[string]string, len(record.Fields))
		for name, value := range record.Fields {
			if allowed[name] {
				fields[name] = value
			}
		}
		var modified time.Time
		if record.LastModifiedTime > 0 {
			modified = time.UnixMilli(record.LastModifiedTime).UTC()
			if modified.After(state.Version.LastModified) {
				state.Version.LastModified = modified
			}
		}
		link := knowledgeSourceURL(def)
		digest := knowledgeDigest(struct {
			Fields   map[string]string
			URL      string
			Modified int64
		}{fields, link, record.LastModifiedTime})
		digests[record.RecordID] = digest
		chunks = append(chunks, knowledge.Chunk{
			Evidence: knowledge.Evidence{
				Source: source, RecordID: record.RecordID, URL: link,
				Version: knowledge.Version{Revision: state.Version.Revision, LastModified: modified, Digest: digest},
			},
			Fields: fields,
		})
	}
	state.Version.Digest = knowledgeDigest(struct {
		Fields  string
		Records map[string]string
	}{fieldDigest, digests})
	return knowledge.Snapshot{
		ACL: knowledge.ACL{Source: source, Proof: proof, CheckedAt: cache.LastSyncedAt}, State: state,
		FieldDigest: fieldDigest, Chunks: chunks,
	}, nil
}

func knowledgeSourceURL(def *model.ListDef) string {
	host := "www.feishu.cn"
	if _, ok := feishu.ParseFeishuLink(def.SourceURL); ok {
		parsed, _ := url.Parse(strings.TrimSpace(def.SourceURL))
		host = parsed.Hostname()
	}
	query := url.Values{"table": {def.TableID}}
	if def.ViewID != "" {
		query.Set("view", def.ViewID)
	}
	link := url.URL{Scheme: "https", Host: host, Path: "/base/" + def.AppToken, RawQuery: query.Encode()}
	return link.String()
}

func knowledgeDigest(v any) string {
	// All inputs are schema structs containing only JSON-native values.
	data, _ := json.Marshal(v)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
