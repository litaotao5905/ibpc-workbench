package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

type memoryTransport func(*http.Request) (*http.Response, error)

func (f memoryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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
	remoteCalls := 0
	http.DefaultTransport = memoryTransport(func(r *http.Request) (*http.Response, error) {
		remoteCalls++
		if r.Header.Get("Authorization") != "Bearer member-fixture" {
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
	wikiAllowed = false
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, wiki); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("wiki access inferred from backing document: %v", err)
	}
	docAllowed = false
	if chunk, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, doc); !errors.Is(err, ErrMemoryUnverified) || chunk.Fields != nil {
		t.Fatalf("document denial was ignored: %+v %v", chunk, err)
	}
	memberInChat = false
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, conv); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("chat membership was cached: %v", err)
	}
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
	if err := s.SaveProjectBackground(admin, p, nil, []string{good.SourceID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadMemorySource(ctx, member, MemoryManageFeature, good); !errors.Is(err, ErrMemoryUnverified) {
		t.Fatalf("deleted background remained accessible: %v", err)
	}
}
