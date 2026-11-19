package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/model"
)

func TestMemoryScopedCatalogAvoidsUnrelatedDefaultProjectSources(t *testing.T) {
	s, admin, member := memoryTestService(t, false)
	s.ConfigureMemory(nil, memoryTestScreen)
	if err := s.AddProjectGlobalLink(admin, "default", model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: "7699742607605337023"}); err != nil {
		t.Fatal(err)
	}
	chat := s.ProjectChatID()
	for i := 0; i < 260; i++ {
		conv := &model.Conversation{ID: fmt.Sprintf("conv_%03d", i), ChatID: chat, RootMessageID: fmt.Sprintf("om_memory_%03d", i)}
		if err := s.store.AddConversation(conv); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: member.OpenID, AccessToken: "member-fixture", AuthorizedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	installMemoryTransport(t, func(r *http.Request) string {
		t.Errorf("scoped metadata lookup issued an unrelated Feishu request: %s", r.URL.Path)
		return `{"code":403}`
	})
	ctx := context.Background()
	list := MemorySourceRef{Kind: MemoryList, SourceID: "lst_1794572447985302896", RecordID: "record_feedback_fixture"}
	for _, tc := range []struct {
		scope knowledge.Scope
		want  []MemorySourceRef
	}{
		{scope: knowledge.Scope{SourceTypes: []knowledge.SourceType{knowledge.SourceList}, SourceIDs: []string{list.SourceID}}},
		{
			scope: knowledge.Scope{SourceTypes: []knowledge.SourceType{"conversation"}, SourceIDs: []string{"conv_259"}},
			want:  []MemorySourceRef{{Kind: MemoryConversation, SourceID: "conv_259", RecordID: "om_memory_259"}},
		},
	} {
		got, partial, err := s.MemorySourceCatalogScoped(ctx, member, MemoryManageFeature, tc.scope)
		if err != nil || partial || !slices.Equal(got, tc.want) {
			t.Fatalf("scoped catalog: got=%+v partial=%v err=%v", got, partial, err)
		}
	}
	checks := 0
	s.ConfigureMemory(knowledgetest.SearchFunc(func(ctx context.Context, projectID, openID string, scope knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
		checks++
		refs, partial, err := s.MemorySourceCatalogScoped(ctx, member, MemoryFeature(scope.Feature), scope)
		if err != nil || partial || len(refs) != 0 || projectID != "default" || openID != member.OpenID ||
			!slices.Equal(scope.SourceTypes, []knowledge.SourceType{knowledge.SourceList}) || !slices.Equal(scope.SourceIDs, []string{list.SourceID}) {
			t.Fatalf("list proposal walked other sources: %+v %v %v scope=%+v", refs, partial, err, scope)
		}
		return knowledge.Result{Coverage: knowledge.CoverageComplete, Hits: []knowledge.Chunk{{
			Evidence: knowledge.Evidence{
				Source:   knowledge.Source{ProjectID: projectID, OpenID: openID, SourceID: list.SourceID, Type: knowledge.SourceList},
				RecordID: list.RecordID, Version: knowledge.Version{Digest: "list_version"},
			},
			Fields: map[string]string{"问题描述": "反馈入口"},
		}}}, nil
	}), memoryTestScreen)
	item, err := s.Memory().Propose(ctx, member, "", MemoryProposal{Kind: MemoryResolution, Sources: []MemorySourceRef{list}})
	if err != nil || item.Status != MemoryCandidate || checks != 2 {
		t.Fatalf("expected initial proof and a second live proof for proposal: %+v checks=%d err=%v", item, checks, err)
	}
}

func TestMemoryWikiSpaceDiscoveryAndLifecycle(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, false)
	installMemoryCatalogFixture(s)
	const spaceID, otherSpace = "7699742607605337023", "7699742607605999999"
	const folder, child, root, doc = "wik_memory_folder", "wik_memory_child", "wik_memory_root", "doc_memory_child"
	const spaces = "/open-apis/wiki/v2/spaces/"
	if err := s.AddProjectGlobalLink(admin, "default", model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: spaceID}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []Actor{admin, member} {
		if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: user.OpenID, AccessToken: user.OpenID, AuthorizedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	insideSpace, canReadSpace, canReadNode, canReadRaw := true, true, true, true
	revision, listings, rawReads := 1, 0, 0
	content := "Initial review notes"
	node := func(space, token, parent, objType, objToken string, hasChild bool) string {
		return fmt.Sprintf(`{"space_id":%q,"node_token":%q,"parent_node_token":%q,"obj_type":%q,"obj_token":%q,"has_child":%t}`, space, token, parent, objType, objToken, hasChild)
	}
	childNode := func() string {
		space := spaceID
		if !insideSpace {
			space = otherSpace
		}
		return node(space, child, folder, "docx", doc, false)
	}
	installMemoryTransport(t, func(r *http.Request) string {
		isAdmin := r.Header.Get("Authorization") == "Bearer "+admin.OpenID
		if !isAdmin && r.Header.Get("Authorization") != "Bearer "+member.OpenID {
			t.Errorf("used a different Feishu identity")
			return `{"code":403}`
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case spaces + spaceID:
			if !isAdmin && !canReadSpace {
				return `{"code":131006}`
			}
			return fmt.Sprintf(`{"code":0,"data":{"space":{"space_id":%q}}}`, spaceID)
		case spaces + spaceID + "/nodes":
			listings++
			switch {
			case q.Get("parent_node_token") == folder && insideSpace && (isAdmin || canReadNode):
				return `{"code":0,"data":{"has_more":false,"items":[` + childNode() + `]}}`
			case q.Get("parent_node_token") == folder:
				return `{"code":0,"data":{"has_more":false,"items":[]}}`
			case q.Get("page_token") == "page2":
				return `{"code":0,"data":{"has_more":false,"items":[` + node(spaceID, root, "", "docx", doc, false) + `]}}`
			default:
				return `{"code":0,"data":{"has_more":true,"page_token":"page2","items":[` + node(spaceID, folder, "", "folder", "", true) + `]}}`
			}
		case spaces + "get_node":
			switch q.Get("token") {
			case child:
				if !isAdmin && !canReadNode {
					return `{"code":131006}`
				}
				return `{"code":0,"data":{"node":` + childNode() + `}}`
			case root:
				return `{"code":0,"data":{"node":` + node(spaceID, root, "", "docx", doc, false) + `}}`
			case folder:
				return `{"code":0,"data":{"node":` + node(spaceID, folder, "", "folder", "", true) + `}}`
			}
		case "/open-apis/docx/v1/documents/" + doc:
			return fmt.Sprintf(`{"code":0,"data":{"document":{"document_id":%q,"revision_id":%d}}}`, doc, revision)
		case "/open-apis/docx/v1/documents/" + doc + "/raw_content":
			rawReads++
			if !isAdmin && !canReadRaw {
				return `{"code":1770032}`
			}
			return fmt.Sprintf(`{"code":0,"data":{"content":%q}}`, content)
		}
		t.Errorf("unexpected Feishu request: %s", r.URL)
		return `{"code":403}`
	})
	childRef := MemorySourceRef{Kind: MemoryWiki, SourceID: child}
	rootRef := MemorySourceRef{Kind: MemoryWiki, SourceID: root}
	wikiScope := knowledge.Scope{SourceTypes: []knowledge.SourceType{"wiki"}}
	refs, partial, err := s.MemorySourceCatalogScoped(ctx, member, MemoryManageFeature, wikiScope)
	if err != nil || partial || !slices.Equal(refs, []MemorySourceRef{childRef, rootRef}) || listings != 3 || rawReads != 0 {
		t.Fatalf("Wiki discovery: refs=%+v partial=%v err=%v pages=%d raw reads=%d", refs, partial, err, listings, rawReads)
	}
	wikiScope.SourceIDs = []string{child}
	refs, partial, err = s.MemorySourceCatalogScoped(ctx, member, MemoryManageFeature, wikiScope)
	if err != nil || partial || !slices.Equal(refs, []MemorySourceRef{childRef}) || listings != 3 || rawReads != 0 {
		t.Fatalf("exact lookup crawled the space: %+v %v %v pages=%d raw reads=%d", refs, partial, err, listings, rawReads)
	}
	item := confirmSourceMemory(t, s, admin, member, childRef)
	citations, err := s.Memory().ProjectItemSources(ctx, member, item.ID)
	if err != nil || len(citations) != 1 || citations[0].URL != "https://www.feishu.cn/wiki/"+child {
		t.Fatalf("authorized citation: %+v %v", citations, err)
	}
	revision++ // Feishu can update the document without changing its plain text.
	assertSourceMemoryGone(t, s, member, item)
	content = "Updated review notes"
	edited, err := s.Memory().Propose(ctx, admin, item.ID, MemoryProposal{Kind: item.Kind, Sources: []MemorySourceRef{childRef}, Version: item.Version})
	if err != nil || edited.Text != content || edited.Status != MemoryCandidate || edited.Version != item.Version+1 {
		t.Fatalf("incremental revision: %+v %v", edited, err)
	}
	edited, err = s.Memory().Review(ctx, admin, edited.ID, edited.Version)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []*bool{&canReadSpace, &canReadNode, &canReadRaw, &insideSpace} {
		*allowed = false
		if proof, err := s.Memory().ProjectItemSources(ctx, member, item.ID); !errors.Is(err, ErrMemoryMissing) || len(proof) != 0 {
			t.Fatalf("citation leaked after change: %+v %v", proof, err)
		}
		assertSourceMemoryGone(t, s, member, edited)
		*allowed = true
	}
	project := s.GetProject("default")
	if err := s.RemoveProjectGlobalLink(admin, project.ID, project.GlobalLinks[0].ID); err != nil {
		t.Fatal(err)
	}
	assertSourceMemoryGone(t, s, member, edited)
	if err := s.AddProjectGlobalLink(admin, project.ID, model.WorkspaceLink{Source: "wiki", Kind: "node", SpaceID: spaceID, Token: folder}); err != nil {
		t.Fatal(err)
	}
	wikiScope.SourceIDs = nil
	refs, partial, err = s.MemorySourceCatalogScoped(ctx, member, MemoryManageFeature, wikiScope)
	if err != nil || partial || !slices.Equal(refs, []MemorySourceRef{childRef}) {
		t.Fatalf("linked subtree: %+v %v %v", refs, partial, err)
	}
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, rootRef); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("node outside linked subtree was read: %v", err)
	}
	if _, err := s.Memory().ProjectItemSources(ctx, member, edited.ID); err != nil {
		t.Fatalf("citation from linked descendant failed: %v", err)
	}
	if err := s.Memory().Withdraw(ctx, admin, edited.ID, edited.Version); err != nil {
		t.Fatal(err)
	}
	assertSourceMemoryGone(t, s, member, edited)
}

func TestMemoryWikiDiscoveryStopsOnMalformedPagination(t *testing.T) {
	calls := 0
	get := func(path string) ([]byte, error) {
		calls++
		if calls == 2 && !strings.Contains(path, "page_token=repeat") {
			t.Errorf("pagination token missing from %s", path)
		}
		return []byte(`{"code":0,"data":{"has_more":true,"page_token":"repeat","items":[]}}`), nil
	}
	budget := memoryWikiPageBudget
	if memoryWikiDescendants(get, memoryWikiRoot{space: "space1"}, &budget, func(memoryWikiNode) {}) || calls != 2 {
		t.Fatalf("malformed page token was accepted or retried indefinitely: calls=%d", calls)
	}
}
