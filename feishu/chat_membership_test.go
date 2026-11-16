package feishu

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGroupMembershipUsesUserTokenNotBot(t *testing.T) {
	seen := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/chats/oc_abcdefghijklmnopqrstuvwxyz012345/members/is_in_chat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected method %s", r.Method)
		}
		if r.Header.Get("Authorization") == "" {
			t.Error("missing personal token")
		}
		seen++
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"is_in_chat": false}})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	cfg := newTestConfig(server.URL)
	svc := NewIMService(newUserAuthedClient(cfg), cfg)
	member, err := svc.IsInChat("oc_abcdefghijklmnopqrstuvwxyz012345")
	if err != nil || member || seen != 1 {
		t.Fatalf("nonmember incorrectly admitted: member=%v err=%v calls=%d", member, err, seen)
	}
	if _, err = svc.IsInChat("bad"); err == nil {
		t.Fatal("invalid group ID accepted")
	}
}

func TestIsInChatFallsBackToUserChatsOnMissingScope(t *testing.T) {
	target := "oc_abcdefghijklmnopqrstuvwxyz012345"
	other := "oc_99999999999999999999999999999999"
	mux := http.NewServeMux()
	isInChatCalls := 0
	mux.HandleFunc("/open-apis/im/v1/chats/"+target+"/members/is_in_chat", func(w http.ResponseWriter, r *http.Request) {
		isInChatCalls++
		writeJSON(w, 400, map[string]any{"code": 99991672, "msg": "Application missing required scope: im:chat.members:read"})
	})
	mux.HandleFunc("/open-apis/im/v1/chats/"+other+"/members/is_in_chat", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, map[string]any{"code": 99991679, "msg": "Unauthorized. required: [im:chat:readonly]"})
	})
	mux.HandleFunc("/open-apis/im/v1/chats", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("missing personal token")
		}
		pt := r.URL.Query().Get("page_token")
		if pt == "" {
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
				"has_more": true, "page_token": "p2",
				"items": []map[string]any{{"chat_id": "oc_other_1", "name": "Other"}},
			}})
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false, "page_token": "",
			"items": []map[string]any{{"chat_id": target, "name": "Target"}},
		}})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	cfg := newTestConfig(server.URL)
	svc := NewIMService(newUserAuthedClient(cfg), cfg)

	ok, err := svc.IsInChat(target)
	if err != nil || !ok || isInChatCalls != 1 {
		t.Fatalf("expected fallback true via user chats page 2, got ok=%v err=%v calls=%d", ok, err, isInChatCalls)
	}
	ok, err = svc.IsInChat(other)
	if err != nil || ok {
		t.Fatalf("expected false when absent from user chats, got ok=%v err=%v", ok, err)
	}
}
