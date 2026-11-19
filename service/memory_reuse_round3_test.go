package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

const (
	reuseWikiSpace = "7699742607605337023"
	reuseWikiNode  = "wik_reuse_project_guide"
	reuseWikiDoc   = "doc_reuse_project_guide"
	reuseWikiText  = "项目经理查阅指南：标准文档模板涵盖目标、范围、实施计划、验收标准。"
)

type memoryReuseFeishu struct {
	nodeReads      int
	rawReads       int
	listings       int
	conversations  int
	delay          time.Duration
	denyNodeAfter  int
	duringReadCode int
	oauthCode      int
	space          string
}

func setupLiveMemoryReuse(t *testing.T) (*WorkbenchService, Actor, Actor, *memoryReuseFeishu) {
	t.Helper()
	s, admin, member := memoryTestService(t, false)
	s.ConfigureProjectMemory(func(project *WorkbenchService) knowledge.Searcher {
		return project.NewMemoryKnowledgeSearcher()
	}, memoryTestScreen)
	if err := s.AddProjectGlobalLink(admin, "default", model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: reuseWikiSpace}); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []Actor{admin, member} {
		now := time.Now()
		if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{
			OpenID: actor.OpenID, AccessToken: actor.OpenID, AuthorizedAt: now, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	fake := &memoryReuseFeishu{space: reuseWikiSpace}
	installMemoryTransport(t, func(req *http.Request) string {
		viewer := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		if viewer != admin.OpenID && viewer != member.OpenID {
			t.Errorf("unexpected Feishu viewer")
			return `{"code":403}`
		}
		if fake.delay > 0 {
			timer := time.NewTimer(fake.delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-req.Context().Done():
				return `{"code":503}`
			}
		}
		switch req.URL.Path {
		case "/open-apis/authen/v1/user_info":
			if fake.oauthCode != 0 {
				return fmt.Sprintf(`{"code":%d}`, fake.oauthCode)
			}
			return fmt.Sprintf(`{"code":0,"data":{"open_id":%q}}`, viewer)
		case "/open-apis/wiki/v2/spaces/" + reuseWikiSpace:
			return fmt.Sprintf(`{"code":0,"data":{"space":{"space_id":%q}}}`, reuseWikiSpace)
		case "/open-apis/wiki/v2/spaces/get_node":
			fake.nodeReads++
			if fake.denyNodeAfter > 0 && fake.nodeReads > fake.denyNodeAfter {
				return fmt.Sprintf(`{"code":%d}`, fake.duringReadCode)
			}
			if req.URL.Query().Get("token") != reuseWikiNode {
				t.Errorf("opened an unrelated Wiki node: %s", req.URL)
				return `{"code":131006}`
			}
			return fmt.Sprintf(`{"code":0,"data":{"node":{"space_id":%q,"node_token":%q,"obj_type":"docx","obj_token":%q}}}`,
				fake.space, reuseWikiNode, reuseWikiDoc)
		case "/open-apis/docx/v1/documents/" + reuseWikiDoc:
			return fmt.Sprintf(`{"code":0,"data":{"document":{"document_id":%q,"revision_id":9}}}`, reuseWikiDoc)
		case "/open-apis/docx/v1/documents/" + reuseWikiDoc + "/raw_content":
			fake.rawReads++
			return fmt.Sprintf(`{"code":0,"data":{"content":%q}}`, reuseWikiText)
		case "/open-apis/wiki/v2/spaces/" + reuseWikiSpace + "/nodes":
			fake.listings++
			return `{"code":0,"data":{"has_more":true,"page_token":"further","items":[]}}`
		default:
			if strings.HasPrefix(req.URL.Path, "/open-apis/im/") {
				fake.conversations++
			}
			t.Errorf("unexpected live source request: %s", req.URL)
			return `{"code":403}`
		}
	})
	return s, admin, member, fake
}

func confirmLiveWikiMemory(t *testing.T, s *WorkbenchService, admin Actor) ProjectMemory {
	t.Helper()
	m := s.Memory()
	item, err := m.Propose(context.Background(), admin, "", MemoryProposal{
		Kind: MemoryDecision, Sources: []MemorySourceRef{{Kind: MemoryWiki, SourceID: reuseWikiNode}},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err = m.Review(context.Background(), admin, item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestMemoryReuseDefaultProjectWikiExactAtScale(t *testing.T) {
	s, admin, member, fake := setupLiveMemoryReuse(t)
	chat := s.ProjectChatID()
	for i := 0; i < 266; i++ {
		if err := s.store.AddConversation(&model.Conversation{
			ID: fmt.Sprintf("conv_scale_%03d", i), ChatID: chat, RootMessageID: fmt.Sprintf("om_scale_%03d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	item := confirmLiveWikiMemory(t, s, admin)
	m := s.Memory()
	const memories = 1800
	err := m.update(context.Background(), admin, MemoryManageFeature, true, func(data *memoryDiskState) error {
		for i := 1; i < memories; i++ {
			seed := item
			seed.ID = fmt.Sprintf("trusted_%04d", i)
			seed.UpdatedAt = item.UpdatedAt.Add(-time.Duration(i) * time.Second)
			if i%2 == 0 {
				seed.Text = "发布复盘与变更窗口"
				seed.Dependencies = []MemoryDependency{{
					MemorySourceRef: MemorySourceRef{Kind: MemoryConversation, SourceID: "conv_scale_000", RecordID: "om_scale_000"},
					Version:         "unrelated-version",
				}}
			}
			data.Project[seed.ID] = seed
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.nodeReads, fake.rawReads, fake.delay = 0, 0, 25*time.Millisecond

	for _, feature := range []MemoryFeature{MemoryInsightFeature, MemoryConfigFeature} {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		started := time.Now()
		result, err := m.Reuse(ctx, member, feature, "标准文档模板", 4)
		elapsed := time.Since(started)
		cancel()
		if err != nil || len(result.Trusted) != 4 || result.Trusted[0].ID != item.ID ||
			result.SourcesUnverified || result.KnowledgeCoverage != knowledge.CoveragePartial {
			t.Fatalf("%v reuse: %+v, %v", feature, result, err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("%v exceeded the simulated fast-path latency: %v", feature, elapsed)
		}
		t.Logf("%s: %d trusted memories, 266 conversations, result limit 4, %v", feature, memories, elapsed)
	}
	if fake.nodeReads != 4 || fake.rawReads != 2 || fake.listings != 0 || fake.conversations != 0 {
		t.Fatalf("expected one live proof per shared dependency per request: node=%d raw=%d listings=%d conversations=%d",
			fake.nodeReads, fake.rawReads, fake.listings, fake.conversations)
	}

	other := &model.Project{Name: "Other memory project", GroupChatID: "oc_memory_other", MemberIDs: []string{member.OpenID}}
	if err := s.SaveProject(admin, other); err != nil {
		t.Fatal(err)
	}
	otherService, _, err := s.ProjectService(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := otherService.Memory().Reuse(context.Background(), member, MemoryConfigFeature, "标准文档模板", 4)
	if err != nil || len(result.Trusted) != 0 || len(result.Knowledge) != 0 || fake.nodeReads != 4 {
		t.Fatalf("another project reused the source or memory: %+v %v", result, err)
	}
}

func TestMemoryReuseLiveRevocationAndOAuth(t *testing.T) {
	s, admin, member, fake := setupLiveMemoryReuse(t)
	confirmLiveWikiMemory(t, s, admin)
	ctx := context.Background()
	m := s.Memory()
	for _, feature := range []MemoryFeature{MemoryInsightFeature, MemoryConfigFeature} {
		fake.denyNodeAfter = 0
		if got, err := m.Reuse(ctx, member, feature, "标准文档模板", 4); err != nil || len(got.Trusted) != 1 {
			t.Fatalf("%v initial proof: %+v, %v", feature, got, err)
		}
		fake.denyNodeAfter, fake.duringReadCode = fake.nodeReads+1, 131006
		got, err := m.Reuse(ctx, member, feature, "标准文档模板", 4)
		if err != nil || len(got.Trusted) != 0 || len(got.Knowledge) != 0 || !got.SourcesUnverified || !got.Partial {
			t.Fatalf("%v returned a dependency revoked during live proof: %+v, %v", feature, got, err)
		}

		before, err := m.Audit(admin)
		if err != nil {
			t.Fatal(err)
		}
		fake.denyNodeAfter, fake.duringReadCode = fake.nodeReads+1, 99991677
		got, err = m.Reuse(ctx, member, feature, "标准文档模板", 4)
		if !errors.Is(err, ErrMemoryOAuth) || got.Partial || len(got.Trusted)+len(got.Knowledge) != 0 {
			t.Fatalf("%v downgraded token expiry during Wiki proof: %+v, %v", feature, got, err)
		}
		fake.oauthCode = 99991668
		got, err = m.Reuse(ctx, member, feature, "no matching memory", 4)
		if !errors.Is(err, ErrMemoryOAuth) || got.Partial || len(got.Trusted)+len(got.Knowledge) != 0 {
			t.Fatalf("%v downgraded a remotely revoked token: %+v, %v", feature, got, err)
		}
		after, err := m.Audit(admin)
		if err != nil || len(after.Events) != len(before.Events) {
			t.Fatalf("OAuth failure was audited as a reuse: before=%d after=%d %v", len(before.Events), len(after.Events), err)
		}
		fake.oauthCode = 0
	}
	fake.denyNodeAfter = 0
	fake.space = "7699742607605999999"
	got, err := m.Reuse(ctx, member, MemoryConfigFeature, "标准文档模板", 4)
	if err != nil || !got.SourcesUnverified || len(got.Trusted)+len(got.Knowledge) != 0 || fake.listings != 0 {
		t.Fatalf("moved node escaped project scope or fell back to Wiki discovery: %+v, %v", got, err)
	}
}

func TestMemoryReuseBackfillsUnverifiedCandidates(t *testing.T) {
	s, admin, member := memoryTestService(t, true)
	gateway := memoryTestGateway(s)
	ctx := context.Background()
	m := s.Memory()
	items := make([]ProjectMemory, 0, 2)
	for _, ref := range []MemorySourceRef{testMemoryList, testMemoryDoc} {
		item, err := m.Propose(ctx, admin, "", MemoryProposal{
			Kind: MemoryDecision, Sources: []MemorySourceRef{ref},
		})
		if err != nil {
			t.Fatal(err)
		}
		item, err = m.Review(ctx, admin, item.ID, item.Version)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	gateway.denied[member.OpenID] = map[MemorySourceRef]bool{testMemoryDoc: true}
	got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 1)
	if err != nil || !got.SourcesUnverified || len(got.Trusted) != 1 || got.Trusted[0].ID != items[0].ID {
		t.Fatalf("revoked newest memory blocked another trusted candidate: %+v %v", got, err)
	}
}

 
// Regression for the real second-round acceptance question. The ranked memory
// candidate must reach the live source proof; the query must not cause a full
// Wiki-space or conversation crawl.
func TestMemoryReuseChineseQuestionUsesTrustedWikiProof(t *testing.T) {
	s, admin, member, fake := setupLiveMemoryReuse(t)
	item := confirmLiveWikiMemory(t, s, admin)
	fake.nodeReads, fake.rawReads, fake.listings, fake.conversations = 0, 0, 0, 0
	query := "只读查询：项目经理查阅指南里提到的标准文档模板包含哪些内容？"
	for _, feature := range []MemoryFeature{MemoryInsightFeature, MemoryConfigFeature} {
		got, err := s.Memory().Reuse(context.Background(), member, feature, query, 4)
		if err != nil || len(got.Trusted) != 1 || got.Trusted[0].ID != item.ID {
			t.Fatalf("%s full Chinese question missed the trusted Wiki memory: %+v %v", feature, got, err)
		}
	}
	if fake.listings != 0 || fake.conversations != 0 {
		t.Fatalf("exact trusted reuse unexpectedly crawled Wiki or conversations: Wiki=%d conv=%d", fake.listings, fake.conversations)
	}
}
