package feishu

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

const testUserAccessToken = "u-at"

// newUserAuthedClient 构造已完成个人授权（令牌有效）的客户端
func newUserAuthedClient(cfg *config.AppConfig) *Client {
	c := NewClient(cfg)
	c.SetUserAuth(&model.FeishuUserAuth{
		AccessToken:     testUserAccessToken,
		ExpiresAt:       time.Now().Add(time.Hour),
		RefreshToken:    "u-rt",
		RefreshExpireAt: time.Now().Add(30 * 24 * time.Hour),
		AuthType:        "oauth",
		AuthorizedAt:    time.Now(),
		Name:            "测试开发者",
	})
	return c
}

func TestGenerateOAuthURL_ContainsAllScopes(t *testing.T) {
	c := NewClient(newTestConfig("http://unused"))
	raw := c.GenerateOAuthURL("http://localhost/cb", "st")
	if !strings.HasPrefix(raw, "https://accounts.feishu.cn/open-apis/authen/v1/authorize?") {
		t.Fatalf("unexpected oauth endpoint: %s", raw)
	}
	if strings.Contains(raw, "+") {
		t.Fatalf("scope should be encoded with %%20, got: %s", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	if got := u.Query().Get("scope"); got != OAuthScopes {
		t.Fatalf("scope = %q, want %q", got, OAuthScopes)
	}
	for _, sc := range []string{"offline_access", "im:message", "im:message.send_as_user", "im:resource", "im:message:readonly", "im:chat:read", "docx:document", "docs:permission.setting:write_only", "bitable:app", "wiki:wiki:readonly", "drive:drive.metadata:readonly"} {
		if !strings.Contains(" "+OAuthScopes+" ", " "+sc+" ") {
			t.Fatalf("OAuthScopes missing %s", sc)
		}
	}
}

func TestCombinedDevDocOAuthScopesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, scope := range strings.Fields(OAuthScopes + " " + DevDocOAuthScopes) {
		if seen[scope] {
			t.Errorf("duplicate OAuth scope %s", scope)
		}
		seen[scope] = true
	}
}

func TestDoUserRequest_NoAuth_NoTenantFallback(t *testing.T) {
	var tenantCalls, apiCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/test", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&apiCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewClient(newTestConfig(srv.URL))
	_, err := c.DoUserRequest("GET", "/open-apis/test", nil)
	if !errors.Is(err, ErrUserAuthRequired) {
		t.Fatalf("want ErrUserAuthRequired, got %v", err)
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("must not request tenant token, calls = %d", n)
	}
	if n := atomic.LoadInt32(&apiCalls); n != 0 {
		t.Fatalf("api must not be called, calls = %d", n)
	}

	// 有授权时以用户令牌请求
	c.SetUserAuth(&model.FeishuUserAuth{AccessToken: testUserAccessToken, ExpiresAt: time.Now().Add(time.Hour)})
	mux2 := http.NewServeMux()
	var gotAuth atomic.Value
	mux2.HandleFunc("/open-apis/test", func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	srv2 := httptest.NewServer(mux2)
	defer srv2.Close()
	c.cfg.Feishu.BaseURL = srv2.URL
	if _, err := c.DoUserRequest("GET", "/open-apis/test", nil); err != nil {
		t.Fatalf("DoUserRequest: %v", err)
	}
	if v, _ := gotAuth.Load().(string); v != "Bearer "+testUserAccessToken {
		t.Fatalf("Authorization = %q", v)
	}
}

func refreshServer(t *testing.T, calls *int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		writeJSON(w, 200, map[string]any{
			"code":                     0,
			"access_token":             "at-kept",
			"expires_in":               7200,
			"refresh_token":            "rt-kept",
			"refresh_token_expires_in": 604800,
		})
	})
	return httptest.NewServer(mux)
}

func TestKeepUserAuthFresh(t *testing.T) {
	authorizedAt := time.Now().Add(-100 * 24 * time.Hour).Truncate(time.Second)

	t.Run("no auth", func(t *testing.T) {
		var calls int32
		srv := refreshServer(t, &calls)
		defer srv.Close()
		c := NewClient(newTestConfig(srv.URL))
		if err := c.KeepUserAuthFresh(); err != nil {
			t.Fatalf("no auth should return nil, got %v", err)
		}
		if n := atomic.LoadInt32(&calls); n != 0 {
			t.Fatalf("refresh calls = %d", n)
		}
		if info := c.AuthInfo(); info.HasAuth || info.NeedReauth {
			t.Fatalf("unexpected AuthInfo: %+v", info)
		}
	})

	t.Run("not due", func(t *testing.T) {
		var calls int32
		srv := refreshServer(t, &calls)
		defer srv.Close()
		c := NewClient(newTestConfig(srv.URL))
		c.SetUserAuth(&model.FeishuUserAuth{
			AccessToken: "at-old", ExpiresAt: time.Now().Add(time.Hour),
			RefreshToken: "rt-old", RefreshExpireAt: time.Now().Add(7 * 24 * time.Hour),
			AuthorizedAt: authorizedAt,
		})
		if err := c.KeepUserAuthFresh(); err != nil {
			t.Fatalf("KeepUserAuthFresh: %v", err)
		}
		if n := atomic.LoadInt32(&calls); n != 0 {
			t.Fatalf("should not refresh, calls = %d", n)
		}
	})

	cases := []struct {
		name            string
		accessIn        time.Duration
		refreshExpireIn time.Duration
	}{
		{"access expiring", 10 * time.Minute, 7 * 24 * time.Hour},
		{"refresh expiring", 2 * time.Hour, 24 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int32
			srv := refreshServer(t, &calls)
			defer srv.Close()
			c := NewClient(newTestConfig(srv.URL))
			c.SetUserAuth(&model.FeishuUserAuth{
				AccessToken: "at-old", ExpiresAt: time.Now().Add(tc.accessIn),
				RefreshToken: "rt-old", RefreshExpireAt: time.Now().Add(tc.refreshExpireIn),
				AuthType: "oauth", AuthorizedAt: authorizedAt,
			})
			var mu sync.Mutex
			var persisted []*model.FeishuUserAuth
			c.SetAuthPersistHook(func(a *model.FeishuUserAuth) {
				mu.Lock()
				defer mu.Unlock()
				persisted = append(persisted, a)
			})

			if err := c.KeepUserAuthFresh(); err != nil {
				t.Fatalf("KeepUserAuthFresh: %v", err)
			}
			if n := atomic.LoadInt32(&calls); n != 1 {
				t.Fatalf("refresh calls = %d, want 1", n)
			}
			auth := c.GetUserAuth()
			if auth.AccessToken != "at-kept" || auth.RefreshToken != "rt-kept" {
				t.Fatalf("auth not refreshed")
			}
			if !auth.AuthorizedAt.Equal(authorizedAt) {
				t.Fatalf("AuthorizedAt changed: %v -> %v", authorizedAt, auth.AuthorizedAt)
			}
			mu.Lock()
			if len(persisted) != 1 || persisted[0].AccessToken != "at-kept" || !persisted[0].AuthorizedAt.Equal(authorizedAt) {
				mu.Unlock()
				t.Fatalf("persist hook not called correctly: %d", len(persisted))
			}
			mu.Unlock()

			info := c.AuthInfo()
			if !info.HasAuth || info.NeedReauth {
				t.Fatalf("unexpected AuthInfo: %+v", info)
			}
			if !info.ReauthDeadline.Equal(authorizedAt.Add(365 * 24 * time.Hour)) {
				t.Fatalf("ReauthDeadline = %v, want authorizedAt+365d", info.ReauthDeadline)
			}
			if !info.AccessExpiresAt.Equal(auth.ExpiresAt) || !info.RefreshExpiresAt.Equal(auth.RefreshExpireAt) {
				t.Fatalf("expiry mismatch: %+v", info)
			}
		})
	}
}

func TestAuthInfo_ManualTokenDeadlineAndJSON(t *testing.T) {
	c := NewClient(newTestConfig("http://unused"))
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	c.SetUserAuth(&model.FeishuUserAuth{AccessToken: "manual", ExpiresAt: exp, AuthType: "manual", AuthorizedAt: time.Now()})
	info := c.AuthInfo()
	if !info.HasAuth || !info.ReauthDeadline.Equal(exp) {
		t.Fatalf("manual token deadline should equal access expiry: %+v", info)
	}
	// 手动令牌未临期：保活不报错
	if err := c.KeepUserAuthFresh(); err != nil {
		t.Fatalf("KeepUserAuthFresh(manual): %v", err)
	}
	b, _ := json.Marshal(info)
	for _, k := range []string{`"has_auth"`, `"need_reauth"`, `"access_expires_at"`, `"refresh_expires_at"`, `"reauth_deadline"`} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("AuthInfo json missing %s: %s", k, b)
		}
	}
}

// 测试用开发者画像（敏感值仅用于断言其不出现在群消息中）
func testDevProfile() *model.DeveloperProfile {
	return &model.DeveloperProfile{
		DeveloperName: "测试开发者",
		EmployeeID:    "E001",
		Server: model.ServerProfile{
			Host: "10.9.8.7", Port: 2222, Username: "devuser-x", Password: "pw-secret-123", WorkDir: "/srv/work-x",
		},
		Git: model.GitProfile{
			RepoURL: "https://git.example.com/secret-repo.git", Username: "gituser-x", Token: "ghp-secret-token", Branch: "feature-secret-branch",
		},
	}
}

func TestSecureDocAndDispatch_NoSecretsNoMention(t *testing.T) {
	var tenantCalls, patchCalls, unexpected int32
	var mu sync.Mutex
	var patchQuery url.Values
	var patchBody map[string]any
	var blockBodies []string
	var msgBody map[string]any
	var authHeaders []string

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	record := func(r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
	}
	mux.HandleFunc("/open-apis/docx/v1/documents", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		body := readBody(t, r)
		if title, _ := body["title"].(string); strings.Contains(title, "DEV-") {
			t.Errorf("doc title must not contain task info: %s", title)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"document": map[string]any{"document_id": "doxTEST"}}})
	})
	mux.HandleFunc("/open-apis/drive/v2/permissions/doxTEST/public", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		atomic.AddInt32(&patchCalls, 1)
		if r.Method != http.MethodPatch {
			t.Errorf("public permission method = %s", r.Method)
		}
		body := readBody(t, r)
		mu.Lock()
		patchQuery = r.URL.Query()
		patchBody = body
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	mux.HandleFunc("/open-apis/docx/v1/documents/doxTEST/blocks/doxTEST/children", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		blockBodies = append(blockBodies, string(b))
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		body := readBody(t, r)
		mu.Lock()
		msgBody = body
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_new", "thread_id": "omt_new"}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&unexpected, 1)
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		writeJSON(w, 404, map[string]any{"code": 404})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	cfg.Feishu.GroupChatID = "oc_test"
	cfg.Feishu.BotUserID = "ou_bot_should_not_appear"
	cfg.Feishu.BotName = "呆呆鸟"
	client := newUserAuthedClient(cfg)
	drive := NewDriveSecureService(client, cfg)
	im := NewIMService(client, cfg)
	dev := testDevProfile()

	doc, err := drive.CreateEncryptedDevEnvDoc(nil, dev)
	if err != nil {
		t.Fatalf("CreateEncryptedDevEnvDoc(nil task): %v", err)
	}
	if doc.ContentHash == "" || doc.ContentHash != DevProfileHash(dev) {
		t.Fatalf("ContentHash mismatch: %q vs %q", doc.ContentHash, DevProfileHash(dev))
	}
	changed := testDevProfile()
	changed.Server.Password = "another"
	if DevProfileHash(changed) == doc.ContentHash {
		t.Fatalf("hash must change when credentials change")
	}
	if strings.Contains(doc.Summary, dev.Server.Host) || strings.Contains(doc.Summary, dev.Server.Username) {
		t.Fatalf("summary leaks connection info: %s", doc.Summary)
	}

	mu.Lock()
	if patchQuery.Get("type") != "docx" {
		t.Errorf("public PATCH type = %q, want docx", patchQuery.Get("type"))
	}
	if patchBody["link_share_entity"] != "closed" || patchBody["security_entity"] != "only_full_access" {
		t.Errorf("public PATCH body = %v", patchBody)
	}
	if len(blockBodies) == 0 || !strings.Contains(strings.Join(blockBodies, ""), dev.Server.Host) {
		t.Errorf("doc content should contain connection info")
	}
	mu.Unlock()
	if n := atomic.LoadInt32(&patchCalls); n != 1 {
		t.Fatalf("public PATCH calls = %d, want 1", n)
	}

	task := &model.Task{Code: "DEV-003", Title: "我的蓝筹-填写", Module: "我的蓝筹", Description: "备注内容", Status: model.StatusInProgress}
	msgID, threadID, err := im.DispatchTaskTopic(task, "开发协同", "请开始开发", doc, "陶雨")
	if err != nil {
		t.Fatalf("DispatchTaskTopic: %v", err)
	}
	if msgID != "om_new" || threadID != "omt_new" {
		t.Fatalf("ids = %s %s", msgID, threadID)
	}

	mu.Lock()
	content, _ := msgBody["content"].(string)
	mu.Unlock()
	if content == "" {
		t.Fatalf("message content empty")
	}
	for _, bad := range []string{"<at", `\u003cat`, `"tag":"at"`, "ou_bot_should_not_appear",
		dev.Server.Host, dev.Server.Username, dev.Server.Password, dev.Server.WorkDir,
		dev.Git.RepoURL, dev.Git.Username, dev.Git.Token, dev.Git.Branch,
		// 私密文档只能以纯文本 ID 出现：带链接飞书会展开成文档卡片并预览内容，权限就不可控了
		doc.DocURL, "feishu.cn/docx", "https://", `"tag":"a"`,
		"私密文档", "开发机", "【发起人】", "陶雨", "【开发编号】", "🎯"} {
		if strings.Contains(content, bad) {
			t.Fatalf("topic message contains forbidden %q: %s", bad, content)
		}
	}
	for _, want := range []string{"DEV-003", "请开始开发", "开发连接信息见文档：" + doc.DocToken} {
		if !strings.Contains(content, want) {
			t.Fatalf("topic message missing %q: %s", want, content)
		}
	}

	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("tenant token must not be used, calls = %d", n)
	}
	if n := atomic.LoadInt32(&unexpected); n != 0 {
		t.Fatalf("unexpected requests (e.g. permissions members) = %d", n)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, h := range authHeaders {
		if h != "Bearer "+testUserAccessToken {
			t.Fatalf("request not sent with user token: %q", h)
		}
	}
}

func TestDispatchAndReply_RequireUserAuth(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	cfg.Feishu.GroupChatID = "oc_test"
	im := NewIMService(NewClient(cfg), cfg)
	if _, _, err := im.DispatchTaskTopic(nil, "通用", "hi", nil, "陶雨"); !errors.Is(err, ErrUserAuthRequired) {
		t.Fatalf("Dispatch without auth: want ErrUserAuthRequired, got %v", err)
	}
	if _, err := im.SendThreadReply("om_root", "hi"); !errors.Is(err, ErrUserAuthRequired) {
		t.Fatalf("Reply without auth: want ErrUserAuthRequired, got %v", err)
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("tenant calls = %d", n)
	}
}

func TestSendThreadReply_PlainTextNoMention(t *testing.T) {
	var mu sync.Mutex
	var got map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/messages/om_root/reply", func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		mu.Lock()
		got = body
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_reply"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	cfg.Feishu.BotUserID = "ou_bot_should_not_appear"
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	if _, err := s.SendThreadReply("om_root", "继续"); err != nil {
		t.Fatalf("SendThreadReply: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["msg_type"] != "text" {
		t.Fatalf("msg_type = %v", got["msg_type"])
	}
	content, _ := got["content"].(string)
	for _, bad := range []string{"<at", `\u003cat`, `"tag":"at"`, "ou_bot_should_not_appear"} {
		if strings.Contains(content, bad) {
			t.Fatalf("reply contains %q: %s", bad, content)
		}
	}
	if !strings.Contains(content, "继续") {
		t.Fatalf("reply content = %s", content)
	}
}

func TestMapRecordToTask_LinkAssignee(t *testing.T) {
	b := newBitableTestService("http://unused")
	b.memberMu.Lock()
	b.memberByRecord = map[string]model.UserProfileInfo{
		"recA": {Name: "张三", OpenID: "ou_a"},
		"recB": {Name: "李四"},
	}
	b.memberMu.Unlock()
	m := b.cfg.Bitable.FieldMapping

	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"link_record_ids only", map[string]any{"link_record_ids": []any{"recA", "recB"}}, "张三, 李四"},
		{"array with text_arr", []any{map[string]any{"record_ids": []any{"recX"}, "text": "王五,赵六", "text_arr": []any{"王五", "赵六"}, "table_id": "tblC"}}, "王五, 赵六"},
		{"array with text only", []any{map[string]any{"record_ids": []any{"recX"}, "text": "王五", "table_id": "tblC"}}, "王五"},
		{"array record_ids only", []any{map[string]any{"record_ids": []any{"recB"}, "table_id": "tblC"}}, "李四"},
	}
	for _, tc := range cases {
		task := b.mapRecordToTask(bitableRecordItem{RecordID: "r1", Fields: map[string]interface{}{"开发人员": tc.value}}, m)
		if task.Assignee != tc.want {
			t.Errorf("%s: Assignee = %q, want %q", tc.name, task.Assignee, tc.want)
		}
	}
}

func TestFetchTasks_LoadsContactsForBareLinks(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"table_id": "tblC", "name": "通讯录"},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblC/records", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"record_id": "recA", "fields": map[string]any{"姓名": "张三"}},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/records", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"record_id": "rec1", "fields": map[string]any{"序号": 1, "开发人员": map[string]any{"link_record_ids": []any{"recA"}}}},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	tasks, err := b.FetchTasks(false)
	if err != nil {
		t.Fatalf("FetchTasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Assignee != "张三" {
		t.Fatalf("assignee not resolved via contacts: %+v", tasks)
	}
}

func selectFieldsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
		"has_more": false,
		"items": []any{
			map[string]any{"field_id": "f1", "field_name": "开发状态", "type": 3, "property": map[string]any{
				"options": []any{
					map[string]any{"id": "o1", "name": "未开始"},
					map[string]any{"id": "o2", "name": "进行中 50%"},
					map[string]any{"id": "o3", "name": "已完成"},
					map[string]any{"id": "o4", "name": "暂缓"},
				},
			}},
			map[string]any{"field_id": "f2", "field_name": "标签", "type": 4, "property": map[string]any{
				"options": []any{map[string]any{"id": "t1", "name": "前端"}, map[string]any{"id": "t2", "name": "后端"}},
			}},
			map[string]any{"field_id": "f3", "field_name": "备注", "type": 1},
		},
	}})
}

func TestGetFieldOptionsAndUpdateRecordSelect(t *testing.T) {
	var tenantCalls, putCalls int32
	var mu sync.Mutex
	var putBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/fields", selectFieldsHandler)
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/records/rec1", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&putCalls, 1)
		body := readBody(t, r)
		mu.Lock()
		putBody = body
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	opts, err := b.GetFieldOptions("开发状态")
	if err != nil {
		t.Fatalf("GetFieldOptions: %v", err)
	}
	if strings.Join(opts, "|") != "未开始|进行中 50%|已完成|暂缓" {
		t.Fatalf("options = %v", opts)
	}
	if _, err := b.GetFieldOptions("备注"); err == nil {
		t.Fatalf("non-select field should error")
	}

	if name, err := b.UpdateRecordSelect("rec1", "开发状态", "o2"); err != nil || name != "进行中 50%" {
		t.Fatalf("UpdateRecordSelect: %v", err)
	}
	mu.Lock()
	fields, _ := putBody["fields"].(map[string]any)
	mu.Unlock()
	if fields["开发状态"] != "进行中 50%" {
		t.Fatalf("single select written = %v", fields["开发状态"])
	}

	_, err = b.UpdateRecordSelect("rec1", "开发状态", "开发中")
	if err == nil || !strings.Contains(err.Error(), "多维表格【开发状态】无此选项：开发中") {
		t.Fatalf("expected invalid option error, got %v", err)
	}
	if n := atomic.LoadInt32(&putCalls); n != 1 {
		t.Fatalf("invalid option must not PUT, put calls = %d", n)
	}

	if _, err := b.UpdateRecordSelect("rec1", "标签", "后端"); err != nil {
		t.Fatalf("UpdateRecordSelect(multi): %v", err)
	}
	mu.Lock()
	fields, _ = putBody["fields"].(map[string]any)
	mu.Unlock()
	arr, ok := fields["标签"].([]any)
	if !ok || len(arr) != 1 || arr[0] != "后端" {
		t.Fatalf("multi select written = %v", fields["标签"])
	}
}

func TestParseStatusText_RealOptions(t *testing.T) {
	cases := map[string]model.TaskStatus{
		"未开始":     model.StatusPending,
		"进行中 10%": model.StatusInProgress,
		"进行中 50%": model.StatusInProgress,
		"进行中 90%": model.StatusInProgress,
		"已完成":     model.StatusDone,
		"已延迟":     model.StatusBlocked,
		"已取消":     model.StatusBlocked,
		"暂缓":      model.StatusBlocked,
		"不涉及":     model.StatusDone,
		"":        model.StatusPending,
	}
	for in, want := range cases {
		if got := ParseStatusText(in); got != want {
			t.Errorf("ParseStatusText(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestBuildTopicParagraphs_DocRefIsPlainTextAndUnstructured(t *testing.T) {
	doc := &SecureDocResult{DocToken: "doxSECRET123", DocURL: "https://feishu.cn/docx/doxSECRET123"}
	raw, err := json.Marshal(buildTopicParagraphs(nil, "通用话题", "问个问题", doc, "陶雨", "ibpc-web"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, "涉及仓库：ibpc-web，开发连接信息见文档：doxSECRET123") {
		t.Errorf("应只带仓库名和纯文本连接文档 ID: %s", got)
	}
	for _, bad := range []string{doc.DocURL, "feishu.cn", "https://", `"tag":"a"`, "李涛涛", "陶雨", "【发起人】", "私密", "开发机", "📌", "🎯"} {
		if strings.Contains(got, bad) {
			t.Errorf("话题正文不应包含 %q: %s", bad, got)
		}
	}

	// 没有文档时不写文档段，也绝不带结构化外壳
	raw2, _ := json.Marshal(buildTopicParagraphs(nil, "通用话题", "问个问题", nil, "陶雨"))
	if strings.Contains(string(raw2), "发起人") || strings.Contains(string(raw2), "开发连接信息") || strings.Contains(string(raw2), "陶雨") {
		t.Errorf("没有文档时不应出现相关文字或人名: %s", raw2)
	}
}

func TestDeleteDoc(t *testing.T) {
	var mu sync.Mutex
	var method, path, typ, auth string
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/drive/v1/files/doxDEL", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method, path, typ, auth = r.Method, r.URL.Path, r.URL.Query().Get("type"), r.Header.Get("Authorization")
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/doxDENIED", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 99991679, "msg": "permission denied"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	drive := NewDriveSecureService(newUserAuthedClient(cfg), cfg)

	if err := drive.DeleteDoc("doxDEL"); err != nil {
		t.Fatalf("DeleteDoc: %v", err)
	}
	mu.Lock()
	if method != http.MethodDelete || path != "/open-apis/drive/v1/files/doxDEL" || typ != "docx" || auth != "Bearer "+testUserAccessToken {
		t.Errorf("请求不对: %s %s type=%q auth=%q", method, path, typ, auth)
	}
	mu.Unlock()

	if err := drive.DeleteDoc("doxDENIED"); err == nil {
		t.Error("飞书返回业务错误码时应报错")
	}
	if err := drive.DeleteDoc("  "); err == nil {
		t.Error("空 token 应报错")
	}
	// mock 模式不访问飞书
	cfg.Server.Mock = true
	if err := NewDriveSecureService(newUserAuthedClient(cfg), cfg).DeleteDoc("doxDENIED"); err != nil {
		t.Errorf("mock 模式应直接成功: %v", err)
	}
}

func TestRequestRateLimitRetries(t *testing.T) {
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": 0})
		case 2, 3:
			writeJSON(w, http.StatusOK, map[string]any{"code": 99991400})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"code": 0})
		}
	}))
	defer remote.Close()
	client := newUserAuthedClient(newTestConfig(remote.URL))
	data, err := client.DoUserRequest(http.MethodGet, "/test", nil)
	if err != nil || responseCode(data) != 0 || calls.Load() != 4 {
		t.Fatalf("request = %s, %v after %d attempts", data, err, calls.Load())
	}
}

func TestRequestMonthlyQuotaDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": 99991403})
	}))
	defer remote.Close()
	client := newUserAuthedClient(newTestConfig(remote.URL))
	_, err := client.DoUserRequest(http.MethodGet, "/test", nil)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("monthly quota result: %v after %d attempts", err, calls.Load())
	}
}
