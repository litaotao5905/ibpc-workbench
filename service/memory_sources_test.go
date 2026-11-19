package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/model"
)

type memoryTransport func(*http.Request) (*http.Response, error)

func (f memoryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func installMemoryTransport(t *testing.T, respond func(*http.Request) string) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = memoryTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(respond(r)))}, nil
	})
}

func TestMemorySourceAdaptersVerifyCurrentIdentity(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, false)
	s.ConfigureMemory(nil, memoryTestScreen)
	doc := MemorySourceRef{Kind: MemoryDocx, SourceID: "doc_test_registered"}
	wiki := MemorySourceRef{Kind: MemoryWiki, SourceID: "wik_test_registered"}
	conv := MemorySourceRef{Kind: MemoryConversation, SourceID: "conv_memory", RecordID: "om_memory_reply"}
	for _, link := range []model.WorkspaceLink{
		{Token: doc.SourceID, Source: "drive", Kind: "file", ObjType: "docx"},
		{Token: wiki.SourceID, Source: "wiki", Kind: "node", ObjType: "docx"},
	} {
		if err := s.AddProjectGlobalLink(admin, "default", link); err != nil {
			t.Fatal(err)
		}
	}
	chat := s.ProjectChatID()
	if err := s.store.AddConversation(&model.Conversation{ID: conv.SourceID, ChatID: chat, RootMessageID: "om_memory_root"}); err != nil {
		t.Fatal(err)
	}
	if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: member.OpenID, AccessToken: "member-fixture", AuthorizedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	memberInChat, docAllowed, wikiAllowed, deleted := true, true, true, false
	docRevision, changeAfterRead := 1, false
	remoteCalls := 0
	http.DefaultTransport = memoryTransport(func(r *http.Request) (*http.Response, error) {
		remoteCalls++
		if header := r.Header.Get("Authorization"); header != "Bearer member-fixture" && header != "Bearer admin-fixture" {
			t.Errorf("unexpected identity sent to test transport")
			return nil, errors.New("unexpected identity")
		}
		var response string
		switch {
		case strings.HasSuffix(r.URL.Path, "/members/is_in_chat"):
			response = fmt.Sprintf(`{"code":0,"data":{"is_in_chat":%t}}`, memberInChat)
		case strings.HasSuffix(r.URL.Path, "/raw_content"):
			if docAllowed {
				response = `{"code":0,"data":{"content":"Reviewed engineering notes"}}`
			} else {
				response = `{"code":1770032,"data":{"content":"Must never consume unauthorized bodies"}}`
			}
			if changeAfterRead {
				docRevision++
			}
		case strings.HasSuffix(r.URL.Path, "/documents/"+doc.SourceID):
			response = fmt.Sprintf(`{"code":0,"data":{"document":{"document_id":%q,"revision_id":%d}}}`, doc.SourceID, docRevision)
		case strings.HasSuffix(r.URL.Path, "/get_node"):
			if wikiAllowed {
				response = fmt.Sprintf(`{"code":0,"data":{"node":{"space_id":"space1","node_token":%q,"obj_token":%q,"obj_type":"docx"}}}`, wiki.SourceID, doc.SourceID)
			} else {
				response = `{"code":131006,"data":{}}`
			}
		case strings.HasSuffix(r.URL.Path, "/om_memory_root"):
			response = memoryMessageResponse("om_memory_root", "", chat, deleted)
		case strings.HasSuffix(r.URL.Path, "/om_memory_reply"):
			response = memoryMessageResponse("om_memory_reply", "om_memory_root", chat, false)
		default:
			t.Errorf("unexpected source request: %s", r.URL.Path)
			return nil, errors.New("unexpected source request")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	if _, err := s.ReadMemorySource(ctx, admin, MemoryManageFeature, doc); !errors.Is(err, ErrMemoryUnverified) || remoteCalls != 0 {
		t.Fatalf("administrator used another user's or application grant: calls=%d err=%v", remoteCalls, err)
	}
	for _, ref := range []MemorySourceRef{doc, wiki, conv} {
		chunk, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, ref)
		if err != nil || chunk.OpenID != member.OpenID || chunk.ProjectID != "default" || chunk.Version.Digest == "" || chunk.Fields["text"] == "" {
			t.Fatalf("adapter %s: %+v %v", ref.Kind, chunk, err)
		}
	}
	changeAfterRead = true
	if chunk, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, doc); !errors.Is(err, ErrMemoryUnverified) || chunk.Fields != nil {
		t.Fatalf("unstable document version returned content: %+v %v", chunk, err)
	}
	changeAfterRead = false
	if err := s.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: admin.OpenID, AccessToken: "admin-fixture", AuthorizedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	root := conv
	root.RecordID = "om_memory_root"
	catalog, err := s.MemorySourceCatalog(ctx, member, MemoryInsightFeature)
	if err != nil || !slices.Equal(catalog, []MemorySourceRef{root, doc, wiki}) {
		t.Fatalf("source catalog: %+v %v", catalog, err)
	}
	installMemoryCatalogFixture(s)
	docMemory := confirmSourceMemory(t, s, admin, member, doc)
	wikiMemory := confirmSourceMemory(t, s, admin, member, wiki)
	convMemory := confirmSourceMemory(t, s, admin, member, root)
	docRevision++ // A metadata revision must invalidate memory even when plain text is unchanged.
	assertSourceMemoryGone(t, s, member, docMemory)
	assertSourceMemoryGone(t, s, member, wikiMemory)

	docMemory = confirmSourceMemory(t, s, admin, member, doc)
	wikiMemory = confirmSourceMemory(t, s, admin, member, wiki)
	wikiAllowed = false
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, wiki); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("wiki access inferred from backing document: %v", err)
	}
	assertSourceMemoryGone(t, s, member, wikiMemory)
	if _, err := s.Memory().ProjectItem(ctx, member, docMemory.ID); err != nil {
		t.Fatalf("wiki ACL affected accessible document: %v", err)
	}
	docAllowed = false
	if chunk, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, doc); !errors.Is(err, ErrMemoryUnverified) || chunk.Fields != nil {
		t.Fatalf("document denial was ignored: %+v %v", chunk, err)
	}
	assertSourceMemoryGone(t, s, member, docMemory)
	memberInChat = false
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, conv); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("chat membership was cached: %v", err)
	}
	assertSourceMemoryGone(t, s, member, convMemory)
	memberInChat, deleted = true, true
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, conv); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("deleted root did not invalidate reply: %v", err)
	}
}

func memoryMessageResponse(id, root, chat string, deleted bool) string {
	body, _ := json.Marshal(map[string]string{"text": "Approved acceptance decision"})
	return fmt.Sprintf(`{"code":0,"data":{"items":[{"message_id":%q,"root_id":%q,"chat_id":%q,"msg_type":"text","deleted":%t,"body":{"content":%q}}]}}`,
		id, root, chat, deleted, body)
}

func TestMemoryProjectBackgroundRequiresRegistrationAndContentScreen(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	s.ConfigureMemory(nil, memoryTestScreen)
	p := s.GetProject("default")
	if err := s.SaveProjectBackground(admin, p, []ListAttachment{
		{Name: "notes.md", Data: []byte("Acceptance criteria approved")},
		{Name: "sensitive.md", Data: []byte("private fixture")},
	}, nil); err != nil {
		t.Fatal(err)
	}
	p = s.GetProject("default")
	good := MemorySourceRef{Kind: MemoryBackground, SourceID: p.BackgroundFiles[0].ID}
	bad := MemorySourceRef{Kind: MemoryBackground, SourceID: p.BackgroundFiles[1].ID}
	if hit, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, good); err != nil || hit.Fields["text"] != "Acceptance criteria approved" {
		t.Fatalf("expected authorized background: %+v %v", hit, err)
	}
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, bad); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("unsafe source returned by adapter: %v", err)
	}
	second := &model.Project{Name: "Second project", GroupChatID: "oc_background_other", MemberIDs: []string{member.OpenID}}
	if err := s.SaveProject(admin, second); err != nil {
		t.Fatal(err)
	}
	child, _, err := s.ProjectService(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := child.ReadMemorySource(ctx, member, MemoryManageFeature, good); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("background ignored project registration: %v", err)
	}
	if refs, err := child.MemorySourceCatalog(ctx, member, MemoryManageFeature); err != nil || len(refs) != 0 {
		t.Fatalf("source catalog leaked another project: %+v %v", refs, err)
	}
	installMemoryCatalogFixture(s)
	item := confirmSourceMemory(t, s, admin, member, good)
	if err := s.SaveProjectBackground(admin, p, nil, []string{good.SourceID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, good); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("deleted background remained accessible: %v", err)
	}
	assertSourceMemoryGone(t, s, member, item)
}

// The test searcher wires D's discovery and live adapters together. The
// production authority and index are supplied by A during integration.
func installMemoryCatalogFixture(s *WorkbenchService) {
	s.ConfigureProjectMemory(func(project *WorkbenchService) knowledge.Searcher {
		return knowledgetest.SearchFunc(func(ctx context.Context, projectID, openID string, scope knowledge.Scope, query knowledge.Query) (knowledge.Result, error) {
			if projectID != project.Memory().projectID {
				return knowledge.Result{}, knowledge.ErrAccessDenied
			}
			who := Actor{OpenID: openID}
			feature := MemoryFeature(scope.Feature)
			refs, partial, err := project.MemorySourceCatalogScoped(ctx, who, feature, scope)
			if err != nil {
				return knowledge.Result{}, err
			}
			result := knowledge.Result{Coverage: knowledge.CoverageComplete}
			if partial {
				result.Coverage = knowledge.CoveragePartial
			}
			for _, ref := range refs {
				hit, err := project.ReadMemorySource(ctx, who, feature, ref)
				if err == nil && strings.Contains(hit.Fields["text"], query.Text) {
					result.Hits = append(result.Hits, hit)
				}
			}
			return result, nil
		})
	}, memoryTestScreen)
}

func confirmSourceMemory(t *testing.T, s *WorkbenchService, admin, member Actor, ref MemorySourceRef) ProjectMemory {
	t.Helper()
	ctx := context.Background()
	item, err := s.Memory().Propose(ctx, member, "", MemoryProposal{Kind: MemoryDecision, Sources: []MemorySourceRef{ref}})
	if err != nil {
		t.Fatalf("propose from %v: %v", ref, err)
	}
	item, err = s.Memory().Review(ctx, admin, item.ID, item.Version)
	if err != nil {
		t.Fatalf("review from %v: %v", ref, err)
	}
	out, err := s.Memory().Reuse(ctx, member, MemoryInsightFeature, item.Text, 20)
	if err != nil || !slices.ContainsFunc(out.Trusted, func(hit TrustedMemory) bool { return hit.ID == item.ID }) {
		t.Fatalf("expected trusted memory from %v: %+v %v", ref, out, err)
	}
	return item
}

func assertSourceMemoryGone(t *testing.T, s *WorkbenchService, actor Actor, item ProjectMemory) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Memory().ProjectItem(ctx, actor, item.ID); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("invalidated source memory remained available: %v", err)
	}
	out, err := s.Memory().Reuse(ctx, actor, MemoryInsightFeature, item.Text, 20)
	if err != nil || slices.ContainsFunc(out.Trusted, func(hit TrustedMemory) bool { return hit.ID == item.ID }) {
		t.Fatalf("invalidated source was still reused: %+v %v", out, err)
	}
}
