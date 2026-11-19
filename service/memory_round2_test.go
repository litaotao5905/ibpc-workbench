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
	"ibpc-workbench/model"
)

// Regression for the acceptance report: a scoped list proposal in the
// default project must not make a Feishu call for any of its 260 conversations.
func TestMemoryDefaultProjectScopedLifecycleWith260Conversations(t *testing.T) {
	ctx := context.Background()
	s, source, remote := setupKnowledgeSearch(t)
	project := s.GetProject("default")
	project.GroupChatID = "oc_default_fixture"
	project.AdminIDs = []string{viewerKnowledgeA}
	if err := s.projectStore.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 260; i++ {
		if err := s.store.AddConversation(&model.Conversation{
			ID: fmt.Sprintf("conv_fixture_%03d", i), RootMessageID: fmt.Sprintf("om_fixture_%03d", i),
			ChatID: project.GroupChatID, LastMessageAt: time.Unix(int64(i+100), 0),
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.ConfigureProjectMemory(func(project *WorkbenchService) knowledge.Searcher {
		return project.NewMemoryKnowledgeSearcher()
	}, memoryTestScreen)
	actor := Actor{OpenID: viewerKnowledgeA}
	m := s.Memory()
	ref := MemorySourceRef{Kind: MemoryList, SourceID: source, RecordID: "recA"}
	in := MemoryProposal{Kind: MemoryResolution, Sources: []MemorySourceRef{ref}}
	item, err := m.Propose(ctx, actor, "", in)
	if err != nil || item.Status != MemoryCandidate || remote.listReads != 4 {
		t.Fatalf("scoped proposal: %+v, list reads=%d, %v", item, remote.listReads, err)
	}
	scope := MemoryReuseScope{SourceTypes: []MemorySourceKind{MemoryList}, SourceIDs: []string{source}}
	assertTrusted := func(want int) {
		t.Helper()
		for _, feature := range []MemoryFeature{MemoryInsightFeature, MemoryConfigFeature} {
			out, err := m.ReuseScoped(ctx, actor, feature, "", 5, scope)
			if err != nil || len(out.Trusted) != want || len(out.Knowledge) != 1 || out.Knowledge[0].URL == "" {
				t.Fatalf("reuse %q: %+v, %v", feature, out, err)
			}
		}
	}
	assertTrusted(0)
	item, err = m.Review(ctx, actor, item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	assertTrusted(1)
	in.Version = item.Version
	in.Text = "支付 Client"
	item, err = m.Propose(ctx, actor, item.ID, in)
	if err != nil || item.Status != MemoryCandidate {
		t.Fatalf("revision must require another review: %+v %v", item, err)
	}
	assertTrusted(0)
	item, err = m.Review(ctx, actor, item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Withdraw(ctx, actor, item.ID, item.Version); err != nil {
		t.Fatal(err)
	}
	assertTrusted(0)

	request := &memoryCatalogRequest{projectID: project.ID, openID: actor.OpenID,
		scope: MemoryReuseScope{SourceTypes: []MemorySourceKind{MemoryConversation}}}
	refs, err := s.MemorySourceCatalog(context.WithValue(ctx, memoryCatalogKey{}, request), actor, MemoryManageFeature)
	if err != nil || len(refs) != 4 || !request.partial.Load() ||
		!slices.ContainsFunc(refs, func(ref MemorySourceRef) bool { return ref.SourceID == "conv_fixture_259" }) {
		t.Fatalf("broad catalog should cap and mark recent conversations: %+v %v", refs, err)
	}
	request.scope.SourceIDs = []string{"conv_fixture_000"}
	refs, err = s.MemorySourceCatalog(context.WithValue(ctx, memoryCatalogKey{}, request), actor, MemoryManageFeature)
	if err != nil || len(refs) != 1 || refs[0].SourceID != "conv_fixture_000" {
		t.Fatalf("an explicitly selected older conversation must still be discoverable: %+v %v", refs, err)
	}
}

func TestMemoryWikiSpaceDiscoveryAndLiveInvalidation(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, false)
	const space = "7000000000000000123"
	const folder, page, added = "wik_folder_fixture", "wik_page_fixture", "wik_added_fixture"
	const object = "doc_object_fixture"
	if err := s.AddProjectGlobalLink(admin, "default", model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: space}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []Actor{admin, member} {
		if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{
			OpenID: who.OpenID, AccessToken: who.OpenID, AuthorizedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.ConfigureProjectMemory(func(project *WorkbenchService) knowledge.Searcher {
		return project.NewMemoryKnowledgeSearcher()
	}, memoryTestScreen)
	spaceRevoked, nodeRevoked, missing, moved, addedPage := false, false, false, false, false
	revision := 3
	dirReads := 0
	node := func(id, parent, kind string) memoryWikiNode {
		return memoryWikiNode{Space: space, Token: id, Parent: parent, Kind: kind, Object: object, Type: "origin", Child: id == folder}
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = memoryTransport(func(r *http.Request) (*http.Response, error) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if user != admin.OpenID && user != member.OpenID {
			t.Errorf("wiki used another identity")
			return nil, errors.New("unexpected identity")
		}
		q := r.URL.Query()
		var data any
		switch r.URL.Path {
		case "/open-apis/wiki/v2/spaces/" + space:
			if spaceRevoked && user == member.OpenID {
				return knowledgeAPIResponse(http.StatusForbidden, map[string]any{"code": 131006})
			}
			data = map[string]any{"space": map[string]string{"space_id": space}}
		case "/open-apis/wiki/v2/spaces/" + space + "/nodes":
			dirReads++
			if spaceRevoked && user == member.OpenID {
				return knowledgeAPIResponse(http.StatusForbidden, map[string]any{"code": 131006})
			}
			switch {
			case q.Get("parent_node_token") == "" && q.Get("page_token") == "":
				data = map[string]any{"items": []memoryWikiNode{}, "has_more": true, "page_token": "page2"}
			case q.Get("parent_node_token") == "" && q.Get("page_token") == "page2":
				data = map[string]any{"items": []memoryWikiNode{node(folder, "", "bitable")}, "has_more": false}
			case q.Get("parent_node_token") == folder:
				shortcut := node("wik_shortcut_fixture", folder, "docx")
				shortcut.Type = "shortcut"
				nodes := []memoryWikiNode{shortcut}
				if !missing && !moved && !(nodeRevoked && user == member.OpenID) {
					nodes = append(nodes, node(page, folder, "docx"))
				}
				if addedPage {
					nodes = append(nodes, node(added, folder, "docx"))
				}
				data = map[string]any{"items": nodes, "has_more": false}
			default:
				return nil, errors.New("unexpected directory cursor")
			}
		case "/open-apis/wiki/v2/spaces/get_node":
			id := q.Get("token")
			if id != page && id != added && id != folder {
				return nil, errors.New("unexpected node")
			}
			if id == page && (missing || (nodeRevoked && user == member.OpenID)) {
				return knowledgeAPIResponse(http.StatusForbidden, map[string]any{"code": 131006})
			}
			n := node(id, folder, "docx")
			if id == folder {
				n = node(folder, "", "bitable")
			}
			if id == page && moved {
				n.Space = "7000000000000000456"
			}
			data = map[string]any{"node": n}
		case "/open-apis/docx/v1/documents/" + object:
			data = map[string]any{"document": map[string]any{"document_id": object, "revision_id": revision}}
		case "/open-apis/docx/v1/documents/" + object + "/raw_content":
			data = map[string]string{"content": "Wiki rollout notes"}
		default:
			t.Errorf("unexpected Feishu path: %s", r.URL.Path)
			return nil, errors.New("unexpected path")
		}
		return knowledgeAPIResponse(http.StatusOK, map[string]any{"code": 0, "data": data})
	})

	ref := MemorySourceRef{Kind: MemoryWiki, SourceID: page}
	wikiScope := MemoryReuseScope{SourceTypes: []MemorySourceKind{MemoryWiki}}
	knowledgeFor := func(who Actor) MemoryReuseResult {
		t.Helper()
		out, err := s.Memory().ReuseScoped(ctx, who, MemoryConfigFeature, "", 5, wikiScope)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := knowledgeFor(member)
	if len(out.Knowledge) != 1 || out.Knowledge[0].MemorySourceRef != ref || dirReads != 3 {
		t.Fatalf("expected three directory pages and an authorized child: %+v, reads=%d", out, dirReads)
	}
	before := dirReads
	item, err := s.Memory().Propose(ctx, admin, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{ref}})
	if err != nil || dirReads != before {
		t.Fatalf("exact Wiki proof walked its space: %+v, %d, %v", item, dirReads-before, err)
	}
	item, err = s.Memory().Review(ctx, admin, item.ID, item.Version)
	if err != nil || len(knowledgeFor(member).Trusted) != 1 {
		t.Fatalf("confirmed Wiki memory not reusable: %v", err)
	}
	revision++
	addedPage = true
	out = knowledgeFor(member)
	if len(out.Trusted) != 0 || len(out.Knowledge) != 2 {
		t.Fatalf("new node or new revision was ignored: %+v", out)
	}
	item, err = s.Memory().Propose(ctx, admin, item.ID, MemoryProposal{Kind: MemoryDecision, Version: item.Version, Sources: []MemorySourceRef{ref}})
	if err != nil {
		t.Fatal(err)
	}
	item, err = s.Memory().Review(ctx, admin, item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	nodeRevoked = true
	if out := knowledgeFor(member); len(out.Trusted) != 0 || len(out.Knowledge) != 1 || out.Knowledge[0].SourceID == page {
		t.Fatalf("node ACL change leaked text or citation: %+v", out)
	}
	if out := knowledgeFor(admin); len(out.Trusted) != 1 {
		t.Fatalf("member ACL affected an authorized viewer: %+v", out)
	}
	nodeRevoked, spaceRevoked = false, true
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, ref); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("a readable backing document bypassed revoked space access: %v", err)
	}
	spaceRevoked, moved = false, true
	if _, err := s.Memory().ProjectItem(ctx, admin, item.ID); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("move to an unbound space retained its derivative: %v", err)
	}
	moved, missing = false, true
	if out := knowledgeFor(admin); len(out.Trusted) != 0 || len(out.Knowledge) != 1 || out.Knowledge[0].SourceID != added {
		t.Fatalf("deleted child survived discovery: %+v", out)
	}
}

func TestMemoryWikiRegisteredSubtreeRejectsSiblingAndBrokenAncestry(t *testing.T) {
	const root = "wik_subtree_fixture"
	const parent = "wik_parent_fixture"
	const sibling = "wik_sibling_fixture"
	const space = "12345"
	links := []model.WorkspaceLink{{IsGlobal: true, Source: "wiki", Kind: "node", Token: root, SpaceID: space}}
	nodes := map[string]memoryWikiNode{
		root:    {Space: space, Token: root, Type: "origin"},
		parent:  {Space: space, Token: parent, Parent: root, Type: "origin"},
		sibling: {Space: space, Token: sibling, Type: "origin"},
	}
	get := func(path string) ([]byte, error) {
		for token, node := range nodes {
			if strings.Contains(path, "token="+token) {
				return []byte(fmt.Sprintf(`{"code":0,"data":{"node":{"node_token":%q,"parent_node_token":%q,"space_id":%q,"node_type":%q}}}`, node.Token, node.Parent, node.Space, node.Type)), nil
			}
		}
		return nil, ErrMemoryUnverified
	}
	child := memoryWikiNode{Space: space, Token: "wik_child_fixture", Parent: parent, Type: "origin"}
	if !memoryWikiBinding(get, links, child) {
		t.Fatal("verified descendant of registered folder was denied")
	}
	child.Parent = sibling
	if memoryWikiBinding(get, links, child) {
		t.Fatal("an accessible sibling outside the registered subtree was admitted")
	}
	child.Parent = parent
	nodes[parent] = memoryWikiNode{Space: space, Token: parent, Parent: parent, Type: "origin"}
	if memoryWikiBinding(get, links, child) {
		t.Fatal("a cycle was accepted as ancestry")
	}
	delete(nodes, parent)
	if memoryWikiBinding(get, links, child) {
		t.Fatal("an unverifiable ancestor was treated as authorized")
	}
}
