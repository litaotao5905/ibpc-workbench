package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func memoryTestService(t *testing.T, mock bool) (*WorkbenchService, Actor, Actor) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{DataDir: dir, Mock: mock},
		Feishu: config.FeishuConfig{GroupChatID: "oc_test_memory", BaseURL: "https://memory-feishu.invalid"},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := NewWorkbenchService(cfg, store)
	admin := Actor{OpenID: model.SeedAdminOpenID}
	member := Actor{OpenID: "ou_memory_member"}
	if _, err := s.UpsertWorkbenchUser(member.OpenID, "member", model.RoleMember); err != nil {
		t.Fatal(err)
	}
	p := s.GetProject("default")
	p.MemberIDs = append(p.MemberIDs, member.OpenID)
	p.InsightMemberIDs = append(p.InsightMemberIDs, member.OpenID)
	if err := s.SaveProject(admin, p); err != nil {
		t.Fatal(err)
	}
	return s, admin, member
}

func memoryTestScreen(_ context.Context, _, _, text string) (bool, error) {
	return !strings.Contains(text, "private fixture"), nil
}

var testMemoryDoc = MemorySourceRef{Kind: MemoryDocx, SourceID: "doc_test_evidence"}
var testMemoryList = MemorySourceRef{Kind: MemoryList, SourceID: "list_test", RecordID: "record_test"}

type memoryTestSearch struct {
	project       string
	fields        map[MemorySourceRef]map[string]string
	denied        map[string]map[MemorySourceRef]bool
	version       string
	stale         []MemorySourceRef
	wrongIdentity bool
	narrowUser    string
	searchFailure bool
	partial       bool
	mu            sync.Mutex
}

func (g *memoryTestSearch) search(_ context.Context, project, openID string, scope knowledge.Scope, query knowledge.Query) (knowledge.Result, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if project != g.project || (len(scope.SourceIDs) == 0 && g.searchFailure) {
		return knowledge.Result{}, knowledge.ErrAccessDenied
	}
	result := knowledge.Result{Coverage: knowledge.CoverageComplete}
	if g.partial {
		result.Coverage = knowledge.CoveragePartial
	}
	for ref, fields := range g.fields {
		if (len(scope.SourceIDs) > 0 && !slices.Contains(scope.SourceIDs, ref.SourceID)) ||
			(len(scope.SourceTypes) > 0 && !slices.Contains(scope.SourceTypes, knowledge.SourceType(ref.Kind))) {
			continue
		}
		if g.denied[openID][ref] && !(len(scope.SourceIDs) == 0 && slices.Contains(g.stale, ref)) {
			continue
		}
		record := ref.RecordID
		if record == "" {
			record = ref.SourceID
		}
		evidence := knowledge.Evidence{
			Source:   knowledge.Source{ProjectID: project, OpenID: openID, Type: knowledge.SourceType(ref.Kind), SourceID: ref.SourceID},
			RecordID: record, Version: knowledge.Version{Digest: g.version},
		}
		if ref.Kind == MemoryDocx {
			evidence.URL = "https://www.feishu.cn/docx/" + ref.SourceID
		}
		if ref.Kind == MemoryList {
			evidence.URL = "https://test.feishu.cn/record/shared-citation"
		}
		if g.wrongIdentity {
			evidence.OpenID = "ou_unauthorized"
		}
		if g.narrowUser == openID && ref.Kind == MemoryList {
			fields = maps.Clone(fields)
			delete(fields, "Detail")
		}
		matched := query.Text == ""
		for _, value := range fields {
			matched = matched || strings.Contains(value, query.Text)
		}
		if matched {
			result.Hits = append(result.Hits, knowledge.Chunk{Evidence: evidence, Fields: fields})
		}
	}
	return result, nil
}

func memoryTestGateway(s *WorkbenchService) *memoryTestSearch {
	g := &memoryTestSearch{
		project: "default", version: "fixture_v1", denied: map[string]map[MemorySourceRef]bool{},
		fields: map[MemorySourceRef]map[string]string{
			testMemoryDoc:  {"text": "Resolution verified against production behavior."},
			testMemoryList: {"Summary": "Resolution", "Detail": "A confirmed engineering change."},
		},
	}
	s.ConfigureMemory(knowledgetest.SearchFunc(g.search), memoryTestScreen)
	return g
}

func TestMemoryLifecycleAndSourceRevocation(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	m := s.Memory()
	in := MemoryProposal{Kind: MemoryResolution, Sources: []MemorySourceRef{testMemoryDoc, testMemoryList}}
	candidate, err := m.Propose(ctx, member, "", in)
	if err != nil || candidate.Status != MemoryCandidate || candidate.Version != 1 || len(candidate.Dependencies) != 2 {
		t.Fatalf("propose: %+v %v", candidate, err)
	}
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5); err != nil || len(got.Trusted) != 0 || len(got.Knowledge) != 2 {
		t.Fatalf("candidate became trusted: %+v %v", got, err)
	}
	if _, err := m.Review(ctx, member, candidate.ID, 1); !errors.Is(err, ErrMemoryDenied) {
		t.Fatalf("ordinary member reviewed: %v", err)
	}

	g.denied[admin.OpenID] = map[MemorySourceRef]bool{testMemoryDoc: true}
	if _, err := m.Review(ctx, admin, candidate.ID, 1); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("admin bypassed document ACL: %v", err)
	}
	delete(g.denied, admin.OpenID)
	trusted, err := m.Review(ctx, admin, candidate.ID, 1)
	if err != nil || trusted.Status != MemoryTrusted || trusted.ReviewedBy != admin.OpenID || trusted.Version != 2 {
		t.Fatalf("review: %+v %v", trusted, err)
	}
	// A new workbench over the same data directory sees the committed lifecycle.
	reopened := NewWorkbenchService(s.cfg, s.accountStore)
	reopened.ConfigureMemory(knowledgetest.SearchFunc(g.search), memoryTestScreen)
	m = reopened.Memory()
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5); err != nil || len(got.Trusted) != 1 {
		t.Fatalf("trusted revision unavailable after restart: %+v %v", got, err)
	}

	g.denied[member.OpenID] = map[MemorySourceRef]bool{testMemoryDoc: true}
	g.stale = []MemorySourceRef{testMemoryDoc}
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5); err != nil || len(got.Trusted) != 0 || len(got.Knowledge) != 1 || !got.Partial {
		t.Fatalf("revoked data leaked or unrelated evidence failed: %+v %v", got, err)
	}
	if _, err := m.ProjectItem(ctx, member, candidate.ID); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("revoked memory retrievable by ID: %v", err)
	}
	if got, err := m.Reuse(ctx, admin, MemoryConfigFeature, "Resolution", 5); err != nil || len(got.Trusted) != 1 {
		t.Fatalf("revocation affected another actor's still-authorized access: %+v %v", got, err)
	}

	delete(g.denied, member.OpenID)
	g.narrowUser = member.OpenID
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5); err != nil || len(got.Trusted) != 0 {
		t.Fatalf("column ACL reduction leaked stale summary: %+v %v", got, err)
	}
	g.version = "fixture_v2"
	if _, err := m.ProjectItem(ctx, admin, candidate.ID); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("changed source left old version visible: %v", err)
	}
	in.Version = 2
	in.Sources = []MemorySourceRef{testMemoryDoc}
	if _, err := m.Propose(ctx, admin, candidate.ID, in); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatalf("correction dropped inherited dependency: %v", err)
	}
	in.Sources = []MemorySourceRef{testMemoryDoc, testMemoryList}
	in.Text = "A confirmed engineering change."
	revision, err := m.Propose(ctx, admin, candidate.ID, in)
	if err != nil || revision.Version != 3 || revision.Status != MemoryCandidate || revision.ReviewedBy != "" {
		t.Fatalf("correction did not require review: %+v %v", revision, err)
	}
	if _, err := m.Review(ctx, admin, candidate.ID, 2); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("stale version confirmed: %v", err)
	}
	if got, err := m.Reuse(ctx, admin, MemoryInsightFeature, in.Text, 5); err != nil || len(got.Trusted) != 0 {
		t.Fatalf("unreviewed revision was reused: %+v %v", got, err)
	}
	reviewed, err := m.Review(ctx, admin, candidate.ID, revision.Version)
	if err != nil || reviewed.Version != 4 || reviewed.Status != MemoryTrusted {
		t.Fatalf("review revised memory: %+v %v", reviewed, err)
	}
	if got, err := m.Reuse(ctx, admin, MemoryInsightFeature, in.Text, 5); err != nil || len(got.Trusted) != 1 ||
		got.Trusted[0].Version != reviewed.Version || got.Trusted[0].Text != in.Text {
		t.Fatalf("reuse returned old or unreviewed revision: %+v %v", got, err)
	}
	if err := m.Withdraw(ctx, admin, candidate.ID, reviewed.Version); err != nil {
		t.Fatal(err)
	}
	data, err := m.read()
	if err != nil || data.Project[candidate.ID].Text != "" || data.Project[candidate.ID].Status != MemoryWithdrawn {
		t.Fatalf("withdrawal retained body or wrong status: %+v %v", data.Project[candidate.ID], err)
	}
}

func TestMemorySourceDeletionAndFeatureRevocation(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	m := s.Memory()
	candidate, err := m.Propose(ctx, admin, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{testMemoryDoc}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Review(ctx, admin, candidate.ID, candidate.Version); err != nil {
		t.Fatal(err)
	}
	delete(g.fields, testMemoryDoc)
	if got, err := m.Reuse(ctx, admin, MemoryInsightFeature, "Resolution", 5); err != nil || len(got.Trusted) != 0 {
		t.Fatalf("deleted source returned summary: %+v %v", got, err)
	}
	p := s.GetProject("default")
	p.InsightMemberIDs = nil
	if err := s.SaveProject(admin, p); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5); !errors.Is(err, ErrMemoryDenied) || len(got.Knowledge) > 0 {
		t.Fatalf("feature revocation ignored: %+v %v", got, err)
	}
	if _, err := m.Reuse(ctx, member, MemoryConfigFeature, "Resolution", 5); err != nil {
		t.Fatalf("insights permission affected config center: %v", err)
	}
	p.MemberIDs = nil
	if err := s.SaveProject(admin, p); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Reuse(ctx, member, MemoryConfigFeature, "", 5); !errors.Is(err, ErrMemoryDenied) {
		t.Fatalf("project revocation ignored: %v", err)
	}
}

func TestMemoryRejectsUnverifiedSensitiveAndUntrackedContent(t *testing.T) {
	ctx := context.Background()
	s, admin, _ := memoryTestService(t, true)
	in := MemoryProposal{Kind: MemoryAcceptance, Sources: []MemorySourceRef{testMemoryDoc}}
	if _, err := s.Memory().Propose(ctx, admin, "", in); !errors.Is(err, ErrMemoryUnavailable) {
		t.Fatalf("missing gateway did not fail closed: %v", err)
	}
	g := memoryTestGateway(s)
	m := s.Memory()
	g.wrongIdentity = true
	if _, err := m.Propose(ctx, admin, "", in); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("another actor's hit used: %v", err)
	}
	g.wrongIdentity = false
	in.Text = "An assertion absent from the source."
	if _, err := m.Propose(ctx, admin, "", in); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatalf("proposal permitted unsourced text: %v", err)
	}
	in.Text = ""
	for _, unsafe := range []string{"password = example-fixture", "Person: test@example.com", "private fixture in text"} {
		g.fields[testMemoryDoc]["text"] = unsafe
		if _, err := m.Propose(ctx, admin, "", in); !errors.Is(err, ErrMemoryUnverified) {
			t.Fatalf("proposal persisted sensitive source: %v", err)
		}
		if _, err := m.SavePersonal(ctx, admin, "", PersonalMemoryInput{Kind: MemoryDraft, Text: unsafe}); !errors.Is(err, ErrMemorySensitive) {
			t.Fatalf("personal store accepted sensitive content: %v", err)
		}
	}
	s.ConfigureMemory(knowledgetest.SearchFunc(g.search), nil)
	if _, err := s.Memory().SavePersonal(ctx, admin, "", PersonalMemoryInput{Kind: MemoryDraft, Text: "Unclassified draft."}); !errors.Is(err, ErrMemoryUnavailable) {
		t.Fatalf("unclassified content was retained: %v", err)
	}
}

func TestMemoryReuseDiscardsEarlierProofDuringRevocation(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	revoking := false
	docChecks := 0
	s.ConfigureMemory(knowledgetest.SearchFunc(func(ctx context.Context, project, openID string, scope knowledge.Scope, query knowledge.Query) (knowledge.Result, error) {
		if revoking && slices.Contains(scope.SourceIDs, testMemoryDoc.SourceID) {
			docChecks++
			if docChecks == 2 {
				return knowledge.Result{}, knowledge.ErrAccessDenied
			}
		}
		return g.search(ctx, project, openID, scope, query)
	}), memoryTestScreen)
	m := s.Memory()
	candidate, err := m.Propose(ctx, admin, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{testMemoryDoc}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Review(ctx, admin, candidate.ID, candidate.Version); err != nil {
		t.Fatal(err)
	}
	revoking = true
	got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5)
	if err != nil || docChecks != 2 || !got.Partial || len(got.Trusted) != 0 || len(got.Knowledge) != 1 ||
		got.Knowledge[0].MemorySourceRef != testMemoryList || got.Knowledge[0].URL != "https://test.feishu.cn/record/shared-citation" {
		t.Fatalf("final proof must remove both the raw and derived content: %+v, doc checks=%d, err=%v", got, docChecks, err)
	}
}

func TestMemoryReuseGroupsTrustedItemsSharingASource(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	docChecks := 0
	s.ConfigureMemory(knowledgetest.SearchFunc(func(ctx context.Context, project, openID string, scope knowledge.Scope, query knowledge.Query) (knowledge.Result, error) {
		if slices.Contains(scope.SourceIDs, testMemoryDoc.SourceID) {
			docChecks++
		}
		return g.search(ctx, project, openID, scope, query)
	}), memoryTestScreen)
	m := s.Memory()
	for i := 0; i < 4; i++ {
		item, err := m.Propose(ctx, admin, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{testMemoryDoc}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Review(ctx, admin, item.ID, item.Version); err != nil {
			t.Fatal(err)
		}
	}
	docChecks = 0
	got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5)
	if err != nil || len(got.Trusted) != 4 || docChecks != 2 {
		t.Fatalf("expected one initial source check and one final proof: %+v checks=%d err=%v", got, docChecks, err)
	}
}

func TestMemoryListSharedCitation(t *testing.T) {
	for _, tc := range []struct {
		url  string
		safe bool
	}{
		{"https://team.feishu.cn/record/opaque-identifier", true},
		{"https://team.larksuite.com/record/opaque-identifier", true},
		{"https://team.feishu.cn/base/appToken?table=tbl1&record=record_test", true},
		{"https://team.feishu.cn/base/appToken?table=tbl1&record=another_record", false},
		{"https://team.feishu.cn/record/", false},
		{"https://team.feishu.cn/record/opaque-identifier/more", false},
		{"https://team.feishu.cn/record/opaque-identifier?token=extra", false},
		{"https://team.feishu.cn/record/opaque-identifier#extra", false},
		{"https://team.feishu.cn.example.org/record/opaque-identifier", false},
		{"https://user@team.feishu.cn/record/opaque-identifier", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			got := memoryCitation(tc.url, testMemoryList)
			if (tc.safe && got != tc.url) || (!tc.safe && got != "") {
				t.Fatalf("memoryCitation(%q) = %q, safe = %v", tc.url, got, tc.safe)
			}
		})
	}
}

func TestMemoryPersonalIsolationEditDeleteAndExpiry(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	memoryTestGateway(s)
	p := &model.Project{Name: "Second project", GroupChatID: "oc_test_second", MemberIDs: []string{member.OpenID}}
	if err := s.SaveProject(admin, p); err != nil {
		t.Fatal(err)
	}
	second, _, err := s.ProjectService(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := s.Memory()
	now := time.Now().UTC()
	m.now = func() time.Time { return now }
	draft := PersonalMemoryInput{Kind: MemoryDraft, Text: "My project draft", TTLSeconds: 30}
	created, err := m.SavePersonal(ctx, member, "", draft)
	if err != nil || created.Version != 1 {
		t.Fatalf("create: %+v %v", created, err)
	}
	if err := m.DeletePersonal(ctx, admin, created.ID, 1); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("admin deleted another actor's memory: %v", err)
	}
	owners := []struct {
		mem   *MemoryService
		actor Actor
	}{{m, admin}, {second.Memory(), member}}
	for _, owner := range owners {
		if items, err := owner.mem.PersonalItems(ctx, owner.actor); err != nil || len(items) != 0 {
			t.Fatalf("private memory leaked: %+v %v", items, err)
		}
	}
	draft.Version, draft.Disabled, draft.Text = 1, true, "My disabled draft"
	item, err := m.SavePersonal(ctx, member, created.ID, draft)
	if err != nil || item.Version != 2 || !item.Disabled {
		t.Fatalf("disable/edit: %+v %v", item, err)
	}
	if _, err := m.SavePersonal(ctx, member, created.ID, draft); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("stale edit overwrote current version: %v", err)
	}
	if items, err := m.PersonalItems(ctx, member); err != nil || len(items) != 1 || !items[0].Disabled {
		t.Fatalf("owner cannot see disabled item: %+v %v", items, err)
	}
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, "draft", 0); err != nil || len(got.Trusted)+len(got.Knowledge) != 0 {
		t.Fatalf("AI reused private draft: %+v %v", got, err)
	}
	now = now.Add(30 * time.Second)
	if items, err := m.PersonalItems(ctx, member); err != nil || len(items) != 0 {
		t.Fatalf("TTL did not expire: %+v %v", items, err)
	}
	if err := m.DeletePersonal(ctx, member, created.ID, 2); err != nil {
		t.Fatal(err)
	}
	data, err := m.read()
	if err != nil || len(data.Personal[member.OpenID]) != 0 {
		t.Fatalf("personal delete not durable: %+v %v", data.Personal, err)
	}
}

func TestMemoryAuditAndSourceFailureIsolation(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	m := s.Memory()
	item, err := m.Propose(ctx, member, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{testMemoryDoc}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Review(ctx, admin, item.ID, item.Version); err != nil {
		t.Fatal(err)
	}
	g.partial = true
	if out, err := m.Reuse(ctx, admin, MemoryInsightFeature, "", 5); err != nil || !out.Partial || len(out.Knowledge) != 2 {
		t.Fatalf("gateway coverage was lost: %+v %v", out, err)
	}
	g.searchFailure = true
	if out, err := m.Reuse(ctx, admin, MemoryInsightFeature, "", 5); err != nil || !out.Partial || len(out.Trusted) != 1 {
		t.Fatalf("general search failure broke independent exact proof: %+v %v", out, err)
	}
	if err := m.RecordUsage(ctx, member, MemoryInsightFeature, MemoryTokenUsage{InputTokens: 120, OutputTokens: 40}); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordUsage(ctx, admin, MemoryInsightFeature, MemoryTokenUsage{InputTokens: 30, OutputTokens: 10}); err != nil {
		t.Fatal(err)
	}
	if audit, err := m.Audit(member); !errors.Is(err, ErrMemoryDenied) || len(audit.Events) != 0 {
		t.Fatalf("audit accessible to member: %+v %v", audit, err)
	}
	audit, err := m.Audit(admin)
	if err != nil || audit.Tokens[MemoryInsightFeature] != (MemoryTokenUsage{InputTokens: 150, OutputTokens: 50}) || len(audit.Events) != 6 {
		t.Fatalf("incorrect audit or usage: %+v %v", audit, err)
	}
}
