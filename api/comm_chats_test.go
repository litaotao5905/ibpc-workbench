package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestCommChatConfigAndProjectScopedAccess(t *testing.T) {
	h, mux, cfg, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	manager := memberCookie(t, h, testMemberOne, "项目管理员")
	member := memberCookie(t, h, testMemberTwo, "普通成员")
	save := func(body string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := do(mux, http.MethodPost, "/api/projects", body, cookie)
		if w.Code != status {
			t.Fatalf("save %s: %d %s", body, w.Code, w.Body)
		}
		return w
	}
	w := save(fmt.Sprintf(`{"name":"交付项目","group_chat_id":"oc_delivery","admin_ids":[%q],"member_ids":[%q],"comm_chats":[{"chat_id":" oc_mock_comm_1 ","name":" 交付沟通 "},{"chat_id":" "},{"chat_id":"oc_mock_comm_1","name":"重复"}]}`, testMemberOne, testMemberTwo), admin, 200)
	pid, _ := getPath(t, w, "data", "id").(string)
	stored := storage.NewProjectStore(cfg.Snapshot().Server.DataDir).GetProject(pid)
	if len(stored.CommChats) != 1 || stored.CommChats[0] != (model.CommChat{ChatID: "oc_mock_comm_1", Name: "交付沟通"}) {
		t.Fatalf("normalization/persistence: %+v", stored)
	}
	for _, chatID := range []string{"oc_delivery", "oc_test"} {
		w := save(fmt.Sprintf(`{"id":%q,"name":"交付项目","comm_chats":[{"chat_id":%q}]}`, pid, chatID), manager, 400)
		if !strings.Contains(w.Body.String(), "呆呆鸟协同群") {
			t.Fatal(w.Body.String())
		}
	}
	save(`{"name":"另一项目","group_chat_id":"oc_other_collab"}`, admin, 200)
	w = save(fmt.Sprintf(`{"id":%q,"name":"交付项目","comm_chats":[{"chat_id":"oc_other_collab"}]}`, pid), manager, 400)
	if !strings.Contains(w.Body.String(), "呆呆鸟协同群") {
		t.Fatal(w.Body.String())
	}
	save(fmt.Sprintf(`{"id":%q,"name":"交付项目","comm_chats":[{"chat_id":"oc_mock_comm_1","name":"新群名"},{"chat_id":"oc_mock_comm_2","name":"第二群"}]}`, pid), manager, 200)
	save(fmt.Sprintf(`{"id":%q,"name":"交付项目","comm_chats":[]}`, pid), member, 403)
	save(fmt.Sprintf(`{"id":%q,"name":"改项目名"}`, pid), manager, 200)
	list := do(mux, http.MethodGet, "/api/projects", "", member)
	if list.Code != 200 || bytes.Contains(list.Body.Bytes(), []byte("comm_chats")) ||
		bytes.Contains(list.Body.Bytes(), []byte("oc_mock_comm")) {
		t.Fatalf("member project list leaks chats: %s", list.Body)
	}
	list = do(mux, http.MethodGet, "/api/projects", "", manager)
	if !strings.Contains(list.Body.String(), "新群名") || !strings.Contains(list.Body.String(), "第二群") {
		t.Fatalf("manager list: %s", list.Body)
	}
	for _, cookie := range []*http.Cookie{admin, manager, member} {
		w := do(mux, http.MethodGet, "/api/feishu/bot-chats", "", cookie)
		if cookie == member {
			if w.Code != 403 {
				t.Fatalf("member got bot candidates: %s", w.Body)
			}
		} else if w.Code != 200 || !strings.Contains(w.Body.String(), "客户交付沟通群") || !strings.Contains(w.Body.String(), "内部实施沟通群") {
			t.Fatalf("admin bot candidates: %d %s", w.Code, w.Body)
		}
	}

	request := func(target string, cookie *http.Cookie, header bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.AddCookie(cookie)
		if header {
			req.Header.Set("X-Workbench-Project", pid)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	// Even the project and system administrators are only members of the second chat.
	h.checkChatMember = func(openID, chatID string) error {
		if openID == "" {
			t.Error("membership check without caller")
		}
		if chatID == "oc_mock_comm_2" {
			return nil
		}
		return service.ErrNotChatMember
	}
	const base = "/api/comm-chats/oc_mock_comm_1/messages"
	const resource = "/om_oc_mock_comm_1_1/resources/mock_preview?type=image&name=preview.png"
	for _, cookie := range []*http.Cookie{admin, manager, member} {
		w := request("/api/comm-chats", cookie, true)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "第二群") ||
			strings.Contains(w.Body.String(), "新群名") || strings.Contains(w.Body.String(), "oc_mock_comm_1") {
			t.Fatalf("chat list: %d %s", w.Code, w.Body)
		}
		for _, target := range []string{base, base + resource + "&project_id=" + pid} {
			if w := request(target, cookie, target == base); w.Code != 403 {
				t.Fatalf("unguarded %s: %d %s", target, w.Code, w.Body)
			}
		}
	}
	for _, user := range []*model.WorkbenchUser{
		{OpenID: model.SeedAdminOpenID, Role: model.RoleAdmin}, {OpenID: testMemberOne, Role: model.RoleMember},
	} {
		event := service.WorkbenchEvent{Type: "comm_message", ProjectID: pid, ChatID: "oc_mock_comm_1", MsgID: "om_event"}
		if h.canReceiveWorkbenchEvent(user, event) {
			t.Fatalf("SSE membership bypass for %+v", user)
		}
		event.ChatID = "oc_mock_comm_2"
		if !h.canReceiveWorkbenchEvent(user, event) {
			t.Fatalf("SSE denied chat member %+v", user)
		}
	}
	h.checkChatMember = func(string, string) error { return nil }
	if w := request(base+resource+"&project_id="+pid, manager, false); w.Code != 200 ||
		w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, no-store" ||
		!strings.Contains(w.Header().Get("Content-Disposition"), "preview.png") {
		t.Fatalf("resource project_id scope: %d %v %s", w.Code, w.Header(), w.Body)
	}
	forged := strings.Replace(resource, "om_oc_mock_comm_1", "om_oc_mock_comm_2", 1)
	if w := request(base+forged+"&project_id="+pid, manager, false); w.Code != 404 {
		t.Fatalf("cross chat read: %d %s", w.Code, w.Body)
	}
	w = request(base+"?files_only=1", member, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "验收说明.docx") || strings.Contains(w.Body.String(), "今天已完成") {
		t.Fatalf("files only: %d %s", w.Code, w.Body)
	}
	save(fmt.Sprintf(`{"id":%q,"name":"交付项目","comm_chats":[]}`, pid), manager, 200)
	if w := request(base, manager, true); w.Code != 404 {
		t.Fatalf("removed chat remains accessible: %d %s", w.Code, w.Body)
	}
}
