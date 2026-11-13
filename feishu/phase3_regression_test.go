package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestColdThreadHistoryPrefersNewestReplies(t *testing.T) {
	const base int64 = 1700000000000
	const replies = 550
	rawMessage := func(id int) map[string]any {
		return map[string]any{
			"message_id": fmt.Sprintf("om_%d", id), "thread_id": "omt_long",
			"create_time": strconv.FormatInt(base+int64(id), 10), "msg_type": "text",
		}
	}
	var pages atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/messages/om_0", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"data": map[string]any{"items": []any{rawMessage(0)}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		q := r.URL.Query()
		if q.Get("sort_type") != "ByCreateTimeDesc" || q.Get("page_size") != "50" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		offset, _ := strconv.Atoi(q.Get("page_token"))
		var items []any
		for n := replies - offset; n > max(0, replies-offset-50); n-- {
			items = append(items, rawMessage(n))
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{
			"items": items, "has_more": offset+50 < replies, "page_token": strconv.Itoa(offset + 50),
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	im := NewIMService(newUserAuthedClient(cfg), cfg)
	recent, err := im.FetchThreadMessages("omt_long", "om_0")
	if err != nil || len(recent) != 501 || pages.Load() != 10 {
		t.Fatalf("cold history: messages=%d pages=%d err=%v", len(recent), pages.Load(), err)
	}
	if recent[0].ID != "om_0" {
		t.Fatalf("missing root: %s", recent[0].ID)
	}
	for i, msg := range recent[1:] {
		if want := base + int64(i+51); msg.CreatedAt.UnixMilli() != want {
			t.Fatalf("reply %d: timestamp %d, want %d", i, msg.CreatedAt.UnixMilli(), want)
		}
	}
	full, err := im.FetchFullThreadHistory(context.Background(), "omt_long", "om_0")
	if err != nil || len(full) != replies+1 || full[1].ID != "om_1" || full[replies].ID != "om_550" {
		t.Fatalf("full history: messages=%d err=%v", len(full), err)
	}
}

func TestLookupAndFormulaFirstUsableValue(t *testing.T) {
	wrap := func(items ...any) map[string]any { return map[string]any{"type": float64(2), "value": items} }
	if got := extractString(wrap(nil, "  ", []any{map[string]any{}, float64(123456789012345)}, "later")); got != "123456789012345" {
		t.Errorf("lookup text = %q", got)
	}
	if got := extractNumber(wrap("无效", "NaN", nil, "0", float64(5))); got != 0 {
		t.Errorf("numeric zero should be retained: %v", got)
	}
	if got := extractNumber(wrap("", "NaN", "无效", []any{nil, "12.5"}, float64(30))); got != 12.5 {
		t.Errorf("formula number = %v", got)
	}
	if got := extractDate(wrap("无效", nil, float64(1700000000123), "2030-01-01")); got != "2023-11-15" {
		t.Errorf("lookup date = %q", got)
	}
	if got := FormatCellValue(wrap(nil, "", float64(123456789012345), "later"), 19); got != "123456789012345" {
		t.Errorf("formatted lookup = %v", got)
	}
}

func TestLegacyStatusDoesNotGuessOption(t *testing.T) {
	cases := []struct {
		status  model.TaskStatus
		options []string
		want    string
	}{
		{model.StatusInProgress, []string{"未开始", "进行中 10%", "进行中 20%"}, ""},
		{model.StatusInProgress, []string{"开发计划", "进行中 30%"}, "进行中 30%"},
		{model.StatusDone, []string{"未开始", "不涉及"}, ""},
		{model.StatusInProgress, []string{"进行中 30%", "进行中"}, "进行中"},
	}
	for _, tt := range cases {
		if got := matchStatusOption(tt.status, tt.options); got != tt.want {
			t.Errorf("match %s in %v = %q, want %q", tt.status, tt.options, got, tt.want)
		}
	}
}

func TestRefreshCooldownFollowsUserAndGrant(t *testing.T) {
	var badCalls, goodCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode refresh request: %v", err)
		}
		if req.RefreshToken == "bad" {
			badCalls.Add(1)
			writeJSON(w, 200, map[string]any{"code": 20073, "error_description": "revoked"})
			return
		}
		goodCalls.Add(1)
		writeJSON(w, 200, map[string]any{"access_token": "fresh", "expires_in": 7200,
			"refresh_token": "renewed", "refresh_token_expires_in": 86400})
	}))
	defer srv.Close()
	client := NewClient(newTestConfig(srv.URL))
	auth := func(id, refresh string) *model.FeishuUserAuth {
		return &model.FeishuUserAuth{OpenID: id, AuthType: "oauth", AccessToken: "old-" + id,
			RefreshToken: refresh, AuthorizedAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(-time.Minute)}
	}
	a, b := auth("ou_a", "bad"), auth("ou_b", "good")
	client.SetUserAuth(a)
	if err := client.KeepUserAuthFresh(); !errors.Is(err, ErrUserAuthExpired) || !client.AuthInfo().NeedReauth {
		t.Fatalf("first grant should fail and show reauth: %v", err)
	}
	client.SetUserAuth(b)
	if err := client.KeepUserAuthFresh(); err != nil || client.AuthInfo().NeedReauth {
		t.Fatalf("second user should refresh independently: %v", err)
	}
	client.SetUserAuth(nil)
	client.SetUserAuth(a)
	if err := client.KeepUserAuthFresh(); !errors.Is(err, ErrUserAuthExpired) || !client.AuthInfo().NeedReauth || badCalls.Load() != 1 {
		t.Fatalf("returning to first user should preserve cooldown: calls=%d, err=%v", badCalls.Load(), err)
	}
	client.SetUserAuth(auth(a.OpenID, "new-grant"))
	if err := client.KeepUserAuthFresh(); err != nil || client.AuthInfo().NeedReauth || goodCalls.Load() != 2 {
		t.Fatalf("new grant should clear cooldown: calls=%d, err=%v", goodCalls.Load(), err)
	}
}

func TestGrantExpiryAppliesAt365DayBoundary(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("expired grant used remotely: %s", r.URL.Path)
	}))
	defer srv.Close()
	client := NewClient(newTestConfig(srv.URL))
	now := time.Now()
	auth := &model.FeishuUserAuth{
		OpenID: "ou_expiring", AuthType: "oauth", AccessToken: "still-fresh", RefreshToken: "refreshable",
		AuthorizedAt: now.Add(-365 * 24 * time.Hour), ExpiresAt: now.Add(time.Hour), RefreshExpireAt: now.Add(24 * time.Hour),
	}
	if userGrantExpired(auth, now.Add(-time.Millisecond)) || !userGrantExpired(auth, now) {
		t.Fatal("grant must expire at the 365-day boundary")
	}
	client.SetUserAuth(auth)
	if info := client.AuthInfo(); !info.HasAuth || !info.NeedReauth || !client.UserAuthNeedsReauth() || !info.ReauthDeadline.Equal(now) {
		t.Fatalf("inconsistent auth status: %+v", info)
	}
	if err := client.KeepUserAuthFresh(); !errors.Is(err, ErrUserAuthExpired) {
		t.Fatalf("keepalive error = %v", err)
	}
	if _, err := client.DoUserRequest(http.MethodGet, "/protected", nil); !errors.Is(err, ErrUserAuthExpired) {
		t.Fatalf("user request error = %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("unexpected remote requests: %d", requests.Load())
	}
}

func TestTenantTokenInvalidationRetriesOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		rejectBoth bool
	}{
		{"HTTP 200 with invalid-token code", http.StatusOK, false},
		{"HTTP 401", http.StatusUnauthorized, false},
		{"replacement also invalid", http.StatusUnauthorized, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var minted, used atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					writeJSON(w, 200, map[string]any{"tenant_access_token": fmt.Sprintf("tenant-%d", minted.Add(1)), "expire": 7200})
					return
				}
				use := used.Add(1)
				if got, want := r.Header.Get("Authorization"), fmt.Sprintf("Bearer tenant-%d", use); got != want {
					t.Errorf("authorization = %q, want %q", got, want)
				}
				if use == 1 || tc.rejectBoth {
					writeJSON(w, tc.status, map[string]any{"code": 99991668})
					return
				}
				writeJSON(w, 200, map[string]any{"code": 0})
			}))
			defer srv.Close()
			client := NewClient(newTestConfig(srv.URL))
			body, err := client.DoTenantRequest(http.MethodGet, "/protected", nil)
			if minted.Load() != 2 || used.Load() != 2 || (err != nil) != tc.rejectBoth {
				t.Fatalf("minted=%d used=%d body=%s err=%v", minted.Load(), used.Load(), body, err)
			}
		})
	}
}
