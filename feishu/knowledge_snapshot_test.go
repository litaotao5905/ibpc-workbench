package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"ibpc-workbench/model"
)

func TestFetchKnowledgeListRecords_ForbiddenOAuthAndDigestParity(t *testing.T) {
	var tenantCalls, batchCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"items": []any{map[string]any{"table_id": "tbl1", "name": "问题清单", "revision": int64(42)}},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/fields", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"items": []any{
				map[string]any{"field_name": "问题简述", "type": 1, "ui_type": "Text", "is_primary": true},
				map[string]any{"field_name": "详细信息", "type": 20, "ui_type": "Formula"},
			},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records/batch_get", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&batchCalls, 1)
		if got := r.Header.Get("Authorization"); got != "Bearer "+testUserAccessToken {
			t.Errorf("expected user token auth header, got %q", got)
		}
		if r.URL.Query().Get("user_id_type") != "open_id" {
			t.Errorf("expected user_id_type=open_id, got %q", r.URL.RawQuery)
		}
		var req struct {
			RecordIDs       []string `json:"record_ids"`
			WithSharedURL   bool     `json:"with_shared_url"`
			AutomaticFields bool     `json:"automatic_fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode batch_get body: %v", err)
		}
		if !req.WithSharedURL || !req.AutomaticFields {
			t.Errorf("expected with_shared_url & automatic_fields true, got %+v", req)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"records": []any{
				map[string]any{
					"record_id":          "rec1",
					"last_modified_time": int64(1794581875),
					"shared_url":         "https://example.feishu.cn/record/rec1",
					"fields": map[string]any{
						"问题简述": "登录页报错",
						"详细信息": map[string]any{"type": 1, "value": []any{map[string]any{"type": "text", "text": "蓝筹-登录页报错"}}},
					},
				},
				map[string]any{
					"record_id":          "rec_bad_url",
					"last_modified_time": int64(1794581876),
					"shared_url":         "https://example.feishu.cn/base/app1?record=rec_bad_url",
					"fields":             map[string]any{"问题简述": "无效URL应跳过"},
				},
			},
			"forbidden_record_ids": []string{"rec_forb"},
			"absent_record_ids":    []string{"rec_abs"},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"has_more": false,
			"items": []any{
				map[string]any{
					"record_id":          "rec1",
					"last_modified_time": int64(1794581875),
					"fields": map[string]any{
						"问题简述": "登录页报错",
						"详细信息": map[string]any{"type": 1, "value": []any{map[string]any{"type": "text", "text": "蓝筹-登录页报错"}}},
					},
				},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Unauthenticated client must fail closed with ErrUserAuthRequired and zero tenant fallback.
	unauth := newBitableTestService(srv.URL)
	if _, _, err := unauth.FetchKnowledgeListRecords(context.Background(), "app1", "tbl1", []string{"rec1"}); !errors.Is(err, ErrUserAuthRequired) {
		t.Fatalf("expected ErrUserAuthRequired, got %v", err)
	}
	if atomic.LoadInt32(&tenantCalls) != 0 {
		t.Fatalf("must not fetch tenant token without user auth, calls=%d", tenantCalls)
	}

	cfg := newTestConfig(srv.URL)
	authed := NewBitableService(newUserAuthedClient(cfg), cfg)
	cache, urls, err := authed.FetchKnowledgeListRecords(context.Background(), "app1", "tbl1", []string{"rec1", "rec_forb", "rec1", "rec_bad_url", "rec_abs"})
	if err != nil {
		t.Fatalf("FetchKnowledgeListRecords failed: %v", err)
	}
	if atomic.LoadInt32(&batchCalls) != 1 {
		t.Fatalf("expected 1 batch_get call, got %d", batchCalls)
	}
	if len(cache.Records) != 1 || cache.Records[0].RecordID != "rec1" || cache.Records[0].Fields["详细信息"] != "蓝筹-登录页报错" {
		t.Fatalf("unexpected direct records: %+v", cache.Records)
	}
	if urls["rec1"] != "https://example.feishu.cn/record/rec1" || urls["rec_bad_url"] != "" {
		t.Fatalf("unexpected shared url map: %+v", urls)
	}
	if cache.Revision != 42 || cache.Records[0].LastModifiedTime != 1794581875 {
		t.Fatalf("unexpected metadata: rev=%d mod=%d", cache.Revision, cache.Records[0].LastModifiedTime)
	}

	fullCache, err := authed.FetchKnowledgeList(context.Background(), "app1", "tbl1", "", false)
	if err != nil {
		t.Fatalf("FetchKnowledgeList failed: %v", err)
	}
	if fullCache.Records[0].Fields["详细信息"] != cache.Records[0].Fields["详细信息"] || fullCache.Records[0].LastModifiedTime != cache.Records[0].LastModifiedTime {
		t.Fatalf("parity mismatch: full=%+v direct=%+v", fullCache.Records[0], cache.Records[0])
	}
}

func TestCreateGenericRecord_FormulaReadBackAndFallback(t *testing.T) {
	var tenantCalls int32
	var batchShouldFail atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"items": []any{map[string]any{"table_id": "tbl1", "name": "问题清单", "revision": int64(1)}},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method: %s", r.Method)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"record": map[string]any{
				"record_id": "recNew1",
				"fields": map[string]any{
					"模块":   "蓝筹",
					"问题简述": "新建无公式回显",
				},
			},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records/batch_get", func(w http.ResponseWriter, r *http.Request) {
		if batchShouldFail.Load() {
			writeJSON(w, 500, map[string]any{"code": 999, "msg": "transient error"})
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{
			"records": []any{
				map[string]any{
					"record_id":          "recNew1",
					"last_modified_time": int64(1794589999),
					"fields": map[string]any{
						"模块":   "蓝筹",
						"问题简述": "新建无公式回显",
						"详细信息": map[string]any{"type": 1, "value": []any{map[string]any{"type": "text", "text": "蓝筹-新建无公式回显"}}},
					},
				},
			},
		}})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := newBitableTestService(srv.URL)
	fields := []model.ListField{
		{Name: "详细信息", Type: 20},
		{Name: "模块", Type: 3},
		{Name: "问题简述", Type: 1},
	}

	rec, err := b.CreateGenericRecord("app1", "tbl1", "", fields, map[string]any{"模块": "蓝筹", "问题简述": "新建无公式回显"})
	if err != nil {
		t.Fatalf("CreateGenericRecord failed: %v", err)
	}
	if rec.Fields["详细信息"] != "蓝筹-新建无公式回显" || rec.LastModifiedTime != 1794589999 {
		t.Fatalf("expected formula read-back in 详细信息, got %+v", rec)
	}

	// Read-back failure should be non-fatal and return the created record cleanly.
	batchShouldFail.Store(true)
	rec2, err := b.CreateGenericRecord("app1", "tbl1", "", fields, map[string]any{"模块": "蓝筹", "问题简述": "新建无公式回显"})
	if err != nil {
		t.Fatalf("CreateGenericRecord fallback failed: %v", err)
	}
	if rec2.RecordID != "recNew1" || rec2.Fields["问题简述"] != "新建无公式回显" {
		t.Fatalf("unexpected fallback record: %+v", rec2)
	}
}
