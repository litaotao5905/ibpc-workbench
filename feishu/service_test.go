package feishu

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"ibpc-workbench/model"
)

func TestSendThreadReply_ReplyInThread(t *testing.T) {
	var tenantCalls int32
	var mu sync.Mutex
	var got map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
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
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	id, err := s.SendThreadReply("om_root", "你好")
	if err != nil {
		t.Fatalf("SendThreadReply: %v", err)
	}
	if id != "om_reply" {
		t.Fatalf("message id = %q", id)
	}
	mu.Lock()
	defer mu.Unlock()
	if v, ok := got["reply_in_thread"].(bool); !ok || !v {
		t.Fatalf("request body missing reply_in_thread=true: %v", got)
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("reply must use user token, tenant calls = %d", n)
	}
}

func TestFetchGroupTopics_PagingAndSkipReplies(t *testing.T) {
	var tenantCalls, listCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&listCalls, 1)
		q := r.URL.Query()
		if q.Get("sort_type") != "ByCreateTimeDesc" || q.Get("page_size") != "50" || q.Get("start_time") == "" || q.Get("container_id") != "oc_test" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		textBody := func(s string) map[string]any { return map[string]any{"content": `{"text":"` + s + `"}`} }
		sender := map[string]any{"id": "ou_x", "sender_type": "user"}
		if q.Get("page_token") == "" {
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
				"has_more":   true,
				"page_token": "p2",
				"items": []any{
					map[string]any{"message_id": "om_1", "msg_type": "text", "create_time": "1700000000000", "sender": sender, "body": textBody("话题一")},
					map[string]any{"message_id": "om_2", "root_id": "om_1", "parent_id": "om_1", "msg_type": "text", "create_time": "1700000001000", "sender": sender, "body": textBody("回复")},
					map[string]any{"message_id": "om_4", "root_id": "om_1", "msg_type": "text", "create_time": "1700000002000", "sender": sender, "body": textBody("回复二")},
				},
			}})
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false,
			"items": []any{
				map[string]any{"message_id": "om_3", "root_id": "om_3", "msg_type": "text", "create_time": "1700000003000", "sender": sender, "body": textBody("话题二")},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	topics, err := s.FetchGroupTopics("oc_test")
	if err != nil {
		t.Fatalf("FetchGroupTopics: %v", err)
	}
	if n := atomic.LoadInt32(&listCalls); n != 2 {
		t.Fatalf("list calls = %d, want 2", n)
	}
	if len(topics) != 2 {
		t.Fatalf("topics = %d, want 2 (replies skipped)", len(topics))
	}
	if topics[0].MessageID != "om_1" || topics[1].MessageID != "om_3" {
		t.Fatalf("unexpected topics: %s, %s", topics[0].MessageID, topics[1].MessageID)
	}
}

func TestFetchThreadMessages_ReturnsError(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 230002, "msg": "bot not in chat"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	if _, err := s.FetchThreadMessages("omt_1", ""); err == nil {
		t.Fatalf("expected error")
	}
}

func newBitableTestService(srvURL string) *BitableService {
	cfg := newTestConfig(srvURL)
	cfg.Bitable.AppToken = "app1"
	cfg.Bitable.TableID = "tblX"
	cfg.Bitable.FieldMapping.Code, cfg.Bitable.FieldMapping.Sort = "序号", "排序" // 旧表口径；未配置 = 动态序号
	b := NewBitableService(NewClient(cfg), cfg)
	b.SetCachedMembers(map[string]model.UserProfileInfo{"占位": {Name: "占位"}})
	return b
}

func TestFetchTasks_PagesAllRecords(t *testing.T) {
	var tenantCalls, pageCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/records", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&pageCalls, 1)
		switch r.URL.Query().Get("page_token") {
		case "":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
				"has_more": true, "page_token": "p2",
				"items": []any{
					map[string]any{"record_id": "rec1", "fields": map[string]any{"序号": 1, "优先级": "P0-紧急", "开发状态": "测试中"}},
					map[string]any{"record_id": "rec2", "fields": map[string]any{"序号": 2, "MVP": "MVP02"}},
				},
			}})
		case "p2":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
				"has_more": false,
				"items": []any{
					map[string]any{"record_id": "r", "fields": map[string]any{"开发状态": "已挂起"}},
				},
			}})
		default:
			t.Errorf("unexpected page_token %q", r.URL.Query().Get("page_token"))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	tasks, err := b.FetchTasks(false)
	if err != nil {
		t.Fatalf("FetchTasks: %v", err)
	}
	if len(tasks) != 3 {
		t.Fatalf("tasks = %d, want 3", len(tasks))
	}
	if tasks[0].Code != "DEV-001" || tasks[0].Priority != "P0" || tasks[0].Status != model.StatusReview {
		t.Fatalf("task0 = %s %s %s", tasks[0].Code, tasks[0].Priority, tasks[0].Status)
	}
	if tasks[1].Priority != "" {
		t.Fatalf("MVP must not be used as priority, got %q", tasks[1].Priority)
	}
	if tasks[2].Code != "DEV-r" || tasks[2].Status != model.StatusBlocked {
		t.Fatalf("task2 = %s %s", tasks[2].Code, tasks[2].Status)
	}
}

func TestFetchTableFields_KeepsSelectOptions(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/fields", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false,
			"items": []any{
				map[string]any{"field_id": "f1", "field_name": "开发状态", "type": 3, "property": map[string]any{
					"options": []any{
						map[string]any{"id": "o1", "name": "未开始"},
						map[string]any{"id": "o2", "name": "已完成"},
					},
				}},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	fields, err := b.FetchTableFields(true)
	if err != nil {
		t.Fatalf("FetchTableFields: %v", err)
	}
	if len(fields) != 1 || len(fields[0].Options) != 2 || fields[0].Options[0] != "未开始" || fields[0].Options[1] != "已完成" {
		t.Fatalf("options not kept: %+v", fields)
	}
	cached := b.CachedFields()
	if len(cached) != 1 || len(cached[0].Options) != 2 {
		t.Fatalf("cache miss: %+v", cached)
	}
	cached[0].Options[0] = "被改"
	again := b.CachedFields()
	if again[0].Options[0] != "未开始" {
		t.Fatal("CachedFields 应返回副本")
	}
}

func TestResolveTableID_ExactMatchCacheAndHint(t *testing.T) {
	var tenantCalls, tableCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tableCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false,
			"items": []any{
				map[string]any{"table_id": "tbl1", "name": "开发清单-旧"},
				map[string]any{"table_id": "tbl2", "name": "通讯录"},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	_, err := b.resolveTableID("app1", "开发清单")
	if err == nil {
		t.Fatalf("fuzzy match must not be used")
	}
	if !strings.Contains(err.Error(), "应用身份") || !strings.Contains(err.Error(), "开发清单-旧") || !strings.Contains(err.Error(), "table_id") {
		t.Fatalf("hint incomplete: %v", err)
	}

	for i := 0; i < 2; i++ {
		id, err := b.resolveTableID("app1", "通讯录")
		if err != nil || id != "tbl2" {
			t.Fatalf("resolve 通讯录 = %q, %v", id, err)
		}
	}
	if n := atomic.LoadInt32(&tableCalls); n != 2 {
		t.Fatalf("table list calls = %d, want 2 (1 miss + 1 cached hit)", n)
	}
}

func TestUpdateRecordStatus_MapsToExistingOption(t *testing.T) {
	var tenantCalls, putCalls int32
	var mu sync.Mutex
	var putBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblX/fields", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false,
			"items": []any{
				map[string]any{"field_id": "f1", "field_name": "开发状态", "type": 3, "property": map[string]any{
					"options": []any{
						map[string]any{"id": "o1", "name": "未开始"},
						map[string]any{"id": "o2", "name": "开发中"},
						map[string]any{"id": "o3", "name": "测试中"},
						map[string]any{"id": "o4", "name": "已完成"},
					},
				}},
			},
		}})
	})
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
	if err := b.UpdateRecordStatus("rec1", model.StatusReview); err != nil {
		t.Fatalf("UpdateRecordStatus: %v", err)
	}
	mu.Lock()
	fields, _ := putBody["fields"].(map[string]any)
	mu.Unlock()
	if fields["开发状态"] != "测试中" {
		t.Fatalf("status written = %v, want 测试中", fields["开发状态"])
	}

	err := b.UpdateRecordStatus("rec1", model.StatusBlocked)
	if err == nil || !strings.Contains(err.Error(), "多维表格状态列无对应选项") {
		t.Fatalf("expected no-option error, got %v", err)
	}
	if n := atomic.LoadInt32(&putCalls); n != 1 {
		t.Fatalf("put calls = %d, want 1", n)
	}
}

func TestParseStatusFromChinese(t *testing.T) {
	cases := map[string]model.TaskStatus{
		"待开发": model.StatusPending,
		"待测试": model.StatusReview,
		"待上线": model.StatusPending,
		"已提测": model.StatusReview,
		"联调中": model.StatusReview,
		"开发中": model.StatusInProgress,
		"进行中": model.StatusInProgress,
		"已完成": model.StatusDone,
		"已上线": model.StatusDone,
		"已验收": model.StatusDone,
		"已挂起": model.StatusBlocked,
		"暂停":  model.StatusBlocked,
		"未完成": model.StatusPending,
	}
	for in, want := range cases {
		if got := parseStatusFromChinese(in); got != want {
			t.Errorf("parseStatusFromChinese(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestNormalizePriority(t *testing.T) {
	cases := map[string]string{"P0": "P0", "p2": "P2", "P1-高": "P1", "【P3】": "P3", "MVP02": "", "P10": "", "高": ""}
	for in, want := range cases {
		if got := normalizePriority(in); got != want {
			t.Errorf("normalizePriority(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExtractDate_CST(t *testing.T) {
	// 2026-10-30 16:30:00 UTC = 2026-10-31 00:30 CST
	if got := extractDate(float64(1793377800000)); got != "2026-10-31" {
		t.Fatalf("extractDate = %s, want 2026-10-31", got)
	}
}

func TestSimulator_NilSafe(t *testing.T) {
	msg := NewSimulator().GenerateReply(nil, nil, "git 分支", nil)
	if msg == nil || msg.Content == "" {
		t.Fatalf("expected reply")
	}
}
