package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ibpc-workbench/feishu"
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
	// Membership is personal. Project association and admin role do not grant access.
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
	const allowed = "/api/comm-chats/oc_mock_comm_2/messages"
	const resource = "/om_oc_mock_comm_1_1/resources/mock_preview?type=image&name=preview.png"
	put := func(body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/comm-chats", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workbench-Project", pid)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	for _, cookie := range []*http.Cookie{admin, manager, member} {
		w := request("/api/comm-chats", cookie, true)
		if w.Code != 200 || getPath(t, w, "data").([]any)[0].(map[string]any)["chat_id"] != "oc_mock_comm_2" ||
			getPath(t, w, "defaults").([]any)[0].(map[string]any)["chat_id"] != "oc_mock_comm_1" {
			t.Fatalf("inherited member chats and project reference: %d %s", w.Code, w.Body)
		}
		if w := request(base, cookie, true); w.Code != 403 {
			t.Fatalf("unguarded %s: %d %s", base, w.Code, w.Body)
		}
	}
	if w := request("/api/comm-chats/candidates?q=%20"+url.QueryEscape("内部实施")+"%20", member, true); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "内部实施沟通群") || strings.Contains(w.Body.String(), "客户交付沟通群") ||
		strings.Contains(w.Body.String(), "oc_delivery") || strings.Contains(w.Body.String(), "oc_test") {
		t.Fatalf("candidates: %d %s", w.Code, w.Body)
	}
	if w := put(`{"chats":[{"chat_id":"oc_delivery","name":"协同群"}]}`, admin); w.Code != 400 || !strings.Contains(w.Body.String(), "呆呆鸟协同群") {
		t.Fatalf("collab pin: %d %s", w.Code, w.Body)
	}
	if w := put(`{"chats":[{"chat_id":"oc_mock_comm_1","name":"新群名"}]}`, admin); w.Code != 403 {
		t.Fatalf("admin pinned a group they are not in: %d %s", w.Code, w.Body)
	}
	if w := put(`{"chats":[{"chat_id":"oc_mock_comm_2","name":"第二群"}]}`, admin); w.Code != 200 || !strings.Contains(w.Body.String(), "第二群") {
		t.Fatalf("admin pin: %d %s", w.Code, w.Body)
	}
	if w := put(`{"chats":[{"chat_id":"oc_mock_comm_2","name":"管理员不该改我的"}]}`, manager); w.Code != 200 {
		t.Fatalf("manager pin: %d %s", w.Code, w.Body)
	}
	if w := request("/api/comm-chats", admin, true); strings.Contains(w.Body.String(), "管理员不该改我的") || !strings.Contains(w.Body.String(), "第二群") {
		t.Fatalf("admin list changed by someone else: %s", w.Body)
	}
	if w := request("/api/comm-chats", member, true); getPath(t, w, "data").([]any)[0].(map[string]any)["name"] != "第二群" {
		t.Fatalf("member inherited another user's edit: %s", w.Body)
	}
	if w := request(allowed, member, true); w.Code != 200 {
		t.Fatalf("inherited chat cannot load messages: %d %s", w.Code, w.Body)
	}
	stored = storage.NewProjectStore(cfg.Snapshot().Server.DataDir).GetProject(pid)
	if len(stored.CommChats) != 2 {
		t.Fatalf("personal list wrote project config: %+v", stored.CommChats)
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
			t.Fatalf("SSE denied pinned member %+v", user)
		}
	}
	if !h.canReceiveWorkbenchEvent(&model.WorkbenchUser{OpenID: testMemberTwo, Role: model.RoleMember}, service.WorkbenchEvent{Type: "comm_message", ProjectID: pid, ChatID: "oc_mock_comm_2", MsgID: "om_event"}) {
		t.Fatal("SSE denied inherited member")
	}
	h.checkChatMember = func(string, string) error { return nil }
	if w := put(`{"chats":[{"chat_id":"oc_mock_comm_1","name":"新群名"},{"chat_id":"oc_mock_comm_2","name":"第二群"}]}`, manager); w.Code != 200 {
		t.Fatalf("pin after rejoining: %d %s", w.Code, w.Body)
	}
	if w := request(base+resource+"&project_id="+pid, manager, false); w.Code != 200 ||
		w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, no-store" ||
		!strings.Contains(w.Header().Get("Content-Disposition"), "preview.png") {
		t.Fatalf("resource project_id scope: %d %v %s", w.Code, w.Header(), w.Body)
	}
	forged := strings.Replace(resource, "om_oc_mock_comm_1", "om_oc_mock_comm_2", 1)
	if w := request(base+forged+"&project_id="+pid, manager, false); w.Code != 404 {
		t.Fatalf("cross chat read: %d %s", w.Code, w.Body)
	}
	w = request(base+"?files_only=1", manager, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "验收说明.docx") || strings.Contains(w.Body.String(), "今天已完成") {
		t.Fatalf("files only: %d %s", w.Code, w.Body)
	}
	if w := put(`{"chats":[]}`, manager); w.Code != 200 {
		t.Fatalf("clear pins: %d %s", w.Code, w.Body)
	}
	if w := request("/api/comm-chats", manager, true); w.Code != 200 || !strings.Contains(w.Body.String(), "\"data\":[]") {
		t.Fatalf("explicit clear inherited defaults again: %d %s", w.Code, w.Body)
	}
	if w := request(base, manager, true); w.Code != 404 {
		t.Fatalf("unselected chat remains accessible: %d %s", w.Code, w.Body)
	}
	if w := request(allowed, admin, true); w.Code != 200 {
		t.Fatalf("admin's own pin was cleared: %d %s", w.Code, w.Body)
	}
}

func TestCommChatPersonalAuthErrors(t *testing.T) {
	h := &Handler{}
	for _, err := range []error{service.ErrViewerAuthRequired, feishu.ErrUserAuthRequired, feishu.ErrUserAuthExpired, fmt.Errorf("99991679: scope required")} {
		w := httptest.NewRecorder()
		h.writeCommErr(w, err)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"need_auth":true`) {
			t.Fatalf("auth error %v returned %d %s", err, w.Code, w.Body)
		}
	}
}
