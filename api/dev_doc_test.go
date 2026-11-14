package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestPersonalCredentialRowsAndDevDocConfirmation(t *testing.T) {
	h, mux, admin, _, cleanup := setupCC(t)
	defer cleanup()
	const profile = "/api/project-profile"
	if w := do(mux, http.MethodPut, profile, `{"server":{"host":"vm.test","username":"legacy","password":"oldSecret"}}`, admin); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	const mixed = `{"server":{"credentials":[{"id":"legacy-password","type":"password","username":"legacy","password":""},{"type":"ssh_key","username":"key-user","ssh_key":"private\nkey"}]}}`
	w := do(mux, http.MethodPut, profile, mixed, admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "oldSecret") || strings.Contains(w.Body.String(), "private") {
		t.Fatal("saving credentials must return only masked values")
	}
	entries := h.svc.GetDevProfile(userIDForTest(t, mux, admin)).Server.CredentialEntries()
	if len(entries) != 2 || entries[0].Password != "oldSecret" || entries[1].SSHKey != "private\nkey" {
		t.Fatal("legacy migration lost the original password or new key")
	}
	if w = do(mux, http.MethodPost, "/api/dev-doc/save", `{}`, admin); w.Code != http.StatusOK {
		t.Fatalf("first generation failed, code=%d", w.Code)
	}
	initial := getPath(t, w, "data", "url")
	if initial == "" {
		t.Fatal("expected document URL")
	}
	if w = do(mux, http.MethodPost, "/api/dev-doc/save", `{}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("update must require confirmation, code=%d", w.Code)
	}
	if w = do(mux, http.MethodPost, "/api/dev-doc/save", `{"confirm":true}`, admin); w.Code != http.StatusOK || getPath(t, w, "data", "url") != initial {
		t.Fatalf("confirmed update must retain the original URL, code=%d", w.Code)
	}
	const selected = "https://example.feishu.cn/docx/customDoc"
	if w = do(mux, http.MethodPost, "/api/dev-doc/save", `{"url":"`+selected+`","confirm":true}`, admin); w.Code != http.StatusOK || getPath(t, w, "data", "url") != selected {
		t.Fatalf("configured document must be the update target, code=%d", w.Code)
	}
	if w = do(mux, http.MethodPost, "/api/dev-doc/save", `{"url":"https://feishu.cn.example.org/docx/customDoc","confirm":true}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("reject URL outside Feishu/Lark hosts, code=%d", w.Code)
	}
	member := memberCookie(t, h, testMemberOne, "其他成员")
	if w = do(mux, http.MethodGet, "/api/dev-doc", "", member); w.Code != http.StatusOK || getPath(t, w, "data", "exists") != false {
		t.Fatalf("other user must not see the owner's document, code=%d", w.Code)
	}

	if w = do(mux, http.MethodPut, profile, `{"server":{"credentials":[]}}`, admin); w.Code != http.StatusOK {
		t.Fatalf("clear credentials failed, code=%d", w.Code)
	}
	cleared := h.svc.GetDevProfile(userIDForTest(t, mux, admin)).Server
	if len(cleared.CredentialEntries()) != 0 || cleared.Password != "" || cleared.SSHKey != "" {
		t.Fatal("deleted credentials must not return through legacy fields")
	}
}

func userIDForTest(t *testing.T, mux *http.ServeMux, cookie *http.Cookie) string {
	t.Helper()
	w := do(mux, http.MethodGet, "/api/auth/me", "", cookie)
	id, _ := getPath(t, w, "data", "open_id").(string)
	if id == "" {
		t.Fatal("authenticated identity missing")
	}
	return id
}
