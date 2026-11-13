package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 回归：这些接口只读本地缓存，不能排在后台飞书同步（开发清单 / 清单 / 话题消息）的令牌锁后面。
// 2026-11-13 反馈「刷新页面加载非常慢」：会话列表等首屏接口在锁上排队，等整轮多维表格同步。
func TestIsLocalRead_CachedEndpointsBypassActorLock(t *testing.T) {
	for _, p := range []string{
		"/api/auth/me", "/api/config", "/api/tasks",
		"/api/bitable/fields", "/api/bitable/status-options", "/api/user-avatars",
		"/api/conversations", "/api/conversation-pins",
		"/api/lists", "/api/lists/abc", "/api/lists/abc/data", "/api/list-items",
		"/api/cell-sync", "/api/dev-doc",
	} {
		if !isLocalRead(httptest.NewRequest(http.MethodGet, p, nil)) {
			t.Errorf("%s 只读本地缓存，应当绕过飞书令牌锁", p)
		}
	}
	// 确实要访问飞书的读、以及所有写操作，仍然要走锁。
	// /api/feishu/auth/status 依赖中间件按登录用户装载令牌，必须走锁。
	for _, p := range []string{"/api/tasks-sync", "/api/bitable/tables", "/api/link-titles", "/api/feishu/auth/status"} {
		if isLocalRead(httptest.NewRequest(http.MethodGet, p, nil)) {
			t.Errorf("%s 需要访问飞书，不应被当作本地读", p)
		}
	}
	if isLocalRead(httptest.NewRequest(http.MethodPost, "/api/lists", nil)) {
		t.Error("写操作不应被当作本地读")
	}
}
