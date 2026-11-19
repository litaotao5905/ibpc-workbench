package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

const knowledgeAcceptanceQuestion = "工作台反馈入口和开发机配置相关问题需要提单，请先协助梳理字段"

func TestKnowledgeAcceptanceDefaultProjectWith260Conversations(t *testing.T) {
	svc, source, feishu := setupKnowledgeSearch(t)
	ctx := context.Background()
	actor := ActorFromUser(svc.accountStore.UserByOpenID(viewerKnowledgeA))
	project := svc.GetProject("default")
	project.GroupChatID = "oc_acceptance_round2"
	if err := svc.projectStore.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	chat, _ := svc.ProjectChat(project)
	for i := 0; i < 260; i++ {
		conv := &model.Conversation{
			ID: fmt.Sprintf("acceptance-conversation-%03d", i), ChatID: chat,
			RootMessageID: fmt.Sprintf("om_acceptance_%03d", i),
		}
		if err := svc.store.AddConversation(conv); err != nil {
			t.Fatal(err)
		}
	}
	search := svc.NewMemoryKnowledgeSearcher()
	svc.ConfigureMemory(search, ConservativeMemoryContentScreen)
	registered, err := svc.MemorySourceCatalog(ctx, actor, MemoryManageFeature)
	if err != nil {
		t.Fatal(err)
	}
	conversations := 0
	for _, ref := range registered {
		if ref.Kind == MemoryConversation {
			conversations++
		}
	}
	if conversations < 260 {
		t.Fatalf("need the real failure's conversation count, got %d", conversations)
	}
	feishu.rows[viewerKnowledgeA][0].Fields["标题"] = "在 iBPC 工作台增加反馈入口"
	// The baseline gateway opened unrelated conversation bindings before filtering.
	transport := http.DefaultTransport
	unrelatedReads := 0
	http.DefaultTransport = knowledgeTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/open-apis/authen/v1/user_info" {
			return knowledgeAPIResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]string{"open_id": actor.OpenID}})
		}
		if !strings.HasPrefix(req.URL.Path, "/open-apis/bitable/") {
			unrelatedReads++
			return knowledgeAPIResponse(http.StatusForbidden, map[string]any{"code": 1254302})
		}
		return transport.RoundTrip(req)
	})
	proposed, err := svc.Memory().Propose(ctx, actor, "", MemoryProposal{
		Kind: MemoryResolution, Sources: []MemorySourceRef{{Kind: MemoryList, SourceID: source, RecordID: "recA"}},
	})
	if err != nil || proposed.Status != MemoryCandidate || len(proposed.Dependencies) != 1 {
		t.Fatalf("list-only proposal did not complete: %+v, %v", proposed, err)
	}
	t.Logf("proposal with %d unrelated conversations: %d record reads, %d citations, %d unrelated requests",
		conversations, feishu.listReads, feishu.citationReads, unrelatedReads)
	if feishu.listReads != 4 || feishu.citationReads != 2 || unrelatedReads != 0 {
		t.Fatal("proposal should use two verified searches with no unrelated source requests")
	}

	reused, err := svc.Memory().Reuse(ctx, actor, MemoryConfigFeature, knowledgeAcceptanceQuestion, 5)
	if err != nil || !reused.Partial || len(reused.Knowledge) != 1 || reused.Knowledge[0].RecordID != "recA" || unrelatedReads != 0 {
		t.Fatalf("scoped reuse did not return the verified record and partial coverage: %+v, %v", reused, err)
	}

	binding := memoryKnowledgeAuthority{knowledgeAuthority{svc, "default", MemoryKnowledgeFeature}}
	conversationType := knowledge.SourceType(MemoryConversation)
	bounded, err := binding.CandidateSources(ctx, "default", actor.OpenID, knowledge.Scope{SourceTypes: []knowledge.SourceType{conversationType}})
	if err != nil || !bounded.Limited || len(bounded.Sources) != knowledgeDiscoveryLimit {
		t.Fatalf("conversation discovery was not bounded: %+v, %v", bounded, err)
	}
	exact, err := binding.CandidateSources(ctx, "default", actor.OpenID, knowledge.Scope{
		SourceIDs: []string{"acceptance-conversation-259"}, SourceTypes: []knowledge.SourceType{conversationType},
	})
	if err != nil || exact.Limited || len(exact.Sources) != 1 || exact.Sources[0].SourceID != "acceptance-conversation-259" {
		t.Fatalf("explicit source should bypass discovery truncation: %+v, %v", exact, err)
	}

	result, err := search.AuthorizedSearch(ctx, "default", actor.OpenID, knowledge.Scope{
		Feature: string(MemoryManageFeature), SourceIDs: []string{"acceptance-conversation-259"},
		SourceTypes: []knowledge.SourceType{conversationType},
	}, knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	if unrelatedReads != 1 {
		t.Fatalf("expect only the explicit conversation's failed permission probe, got %d", unrelatedReads)
	}

	feishu.failCode = 403
	result, err = search.AuthorizedSearch(ctx, "default", actor.OpenID, knowledge.Scope{
		Feature: string(MemoryManageFeature), SourceIDs: []string{source}, SourceTypes: []knowledge.SourceType{knowledge.SourceList},
	}, knowledge.Query{Text: "反馈入口"})
	requireKnowledgeDenied(t, result, err)
}

func TestKnowledgeScopedDiscoveryOmitsUnverifiedSourceButExactSearchDenies(t *testing.T) {
	svc, source, _ := setupKnowledgeSearch(t)
	ctx := context.Background()
	search := svc.NewMemoryKnowledgeSearcher()
	svc.ConfigureMemory(search, ConservativeMemoryContentScreen)
	denied, err := svc.store.CreateListDef(model.ListDef{Name: "denied", AppToken: "basDenied", TableID: "tblDenied"})
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	deniedRequests := 0
	http.DefaultTransport = knowledgeTransport(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/basDenied/") {
			deniedRequests++
			return knowledgeAPIResponse(http.StatusForbidden, map[string]any{"code": 1254302})
		}
		return transport.RoundTrip(req)
	})
	scope := knowledge.Scope{
		Feature: string(MemoryManageFeature), SourceIDs: []string{source},
		SourceTypes: []knowledge.SourceType{knowledge.SourceList},
	}
	query := knowledge.Query{Text: "支付"}
	result, err := search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, scope, query)
	if err != nil || len(result.Hits) != 1 || deniedRequests != 0 {
		t.Fatalf("exact authorized source read unrelated content: %+v, denied requests=%d, %v", result, deniedRequests, err)
	}
	scope.SourceIDs = nil
	result, err = search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, scope, query)
	if err != nil || len(result.Hits) != 1 || len(result.Sources) != 1 || !result.Unverified ||
		result.Sources[0].SourceID != source || result.Coverage != knowledge.CoveragePartial || deniedRequests == 0 {
		t.Fatalf("broad search must omit unverified source and metadata: %+v, %v", result, err)
	}
	scope.SourceIDs = []string{denied.ID}
	result, err = search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, scope, query)
	requireKnowledgeDenied(t, result, err)
}
