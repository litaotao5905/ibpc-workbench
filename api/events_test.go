package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestEventsRequireLoginAndStreamWhileActorLocked(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	unauthenticated := httptest.NewRecorder()
	mux.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/api/events", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("未登录时返回 %d", unauthenticated.Code)
	}

	session, err := h.svc.CreateSession(model.SeedAdminOpenID)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(mux)
	server.Config.WriteTimeout = 5 * time.Second
	server.Start()
	defer server.Close()

	locked, release, unlocked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		h.svc.WithActor(model.SeedAdminOpenID, func() {
			close(locked)
			<-release
		})
		close(unlocked)
	}()
	<-locked
	defer func() {
		close(release)
		<-unlocked
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session.ID})
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" ||
		resp.Header.Get("X-Accel-Buffering") != "no" || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("SSE 状态或响应头异常: %d %v", resp.StatusCode, resp.Header)
	}
	body := bufio.NewReader(resp.Body)
	line, err := body.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "event: status" {
		t.Fatalf("未收到 SSE 状态事件: %q %v", line, err)
	}
	line, err = body.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != `data: {"ready":false}` {
		t.Fatalf("Mock 模式应保留快速轮询: %q %v", line, err)
	}
}

func TestEventsForMemberOutsideDefaultProject(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := cookieFrom(do(mux, http.MethodPost, "/api/auth/mock-login", "{}", nil))
	const id = "ou_11111111111111111111111111111111"
	for _, req := range []struct{ path, body string }{
		{"/api/admin/users", `{"open_id":"` + id + `","name":"member","role":"member"}`},
		{"/api/projects", `{"id":"default","name":"default","member_ids":[]}`},
		{"/api/projects", `{"name":"other","group_chat_id":"oc_other","member_ids":["` + id + `"]}`},
	} {
		res := do(mux, http.MethodPost, req.path, req.body, admin)
		if res.Code != 200 {
			t.Fatal(res.Body.String())
		}
	}
	session, err := h.svc.CreateSession(id)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: sessionCookieName, Value: session.ID}
	if res := do(mux, http.MethodGet, "/api/conversations", "", cookie); res.Code != http.StatusForbidden {
		t.Fatalf("fixture has default access: %d", res.Code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "event: status") {
		t.Fatalf("stream denied: %d %s", res.Code, res.Body.String())
	}
}
