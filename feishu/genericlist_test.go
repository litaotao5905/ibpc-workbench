package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestParseBitableLinkAndFormat(t *testing.T) {
	l, err := ParseBitableLink("https://u0vocx8xrmg.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o&view=vewX1")
	if err != nil || l.AppToken != "UDgwb8rnYaFc75sTsGTcRBKfnPb" || l.TableID != "tblQgr1L0PEBDs5o" || l.ViewID != "vewX1" {
		t.Fatalf("%v %+v", err, l)
	}
	l, err = ParseBitableLink("https://u0vocx8xrmg.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd?table=tblA")
	if err != nil || l.WikiNode != "R9w0wenGNiEGbukBoo0cJQS6nhd" || l.AppToken != "" {
		t.Fatalf("%v %+v", err, l)
	}
	if _, err := ParseBitableLink("https://u0vocx8xrmg.feishu.cn/docx/R9w0wenGNiEGbukBoo0cJQS6nhd"); err == nil {
		t.Fatal("docx 应报错")
	}
	cases := []struct {
		v    interface{}
		typ  int
		want string
	}{
		{[]interface{}{map[string]interface{}{"type": "text", "text": "ab"}, map[string]interface{}{"type": "text", "text": "c"}}, 1, "abc"},
		{[]interface{}{map[string]interface{}{"id": "ou_1", "name": "张三"}, map[string]interface{}{"id": "ou_2", "name": "李四"}}, 11, "张三、李四"},
		{[]interface{}{map[string]interface{}{"file_token": "x", "name": "a.pdf"}}, 17, "a.pdf"},
		{[]interface{}{map[string]interface{}{"record_ids": []interface{}{"r1"}, "text_arr": []interface{}{"甲", "乙"}}}, 18, "甲、乙"},
		{map[string]interface{}{"link": "https://a", "text": "官网"}, 15, "官网"},
		{true, 7, "是"},
		{float64(1735660800000), 5, "2025-01-01"},
		{map[string]interface{}{"type": 2, "value": []interface{}{float64(3)}}, 20, "3"},
		{[]interface{}{"A", "B"}, 4, "A、B"},
	}
	for i, c := range cases {
		if got := FormatCellValue(c.v, c.typ); got != c.want {
			t.Errorf("case %d: got %q want %q", i, got, c.want)
		}
	}
}

func TestFetchGenericTableIncremental(t *testing.T) {
	var tenant, tablesCalls, fieldsCalls, recordsCalls int32
	var rev atomic.Int64
	rev.Store(10)
	var modRec1 atomic.Int64
	modRec1.Store(1001)
	var titleRec1 atomic.Value
	titleRec1.Store("标题1-初始")
	var includeRec2 atomic.Bool
	includeRec2.Store(true)

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenant))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tablesCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"table_id": "tbl1", "name": "需求", "revision": rev.Load()},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/fields", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fieldsCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"field_name": "标题", "type": 1, "is_primary": true},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("automatic_fields") != "true" {
			t.Errorf("expected automatic_fields=true, got %q", r.URL.RawQuery)
		}
		atomic.AddInt32(&recordsCalls, 1)
		items := []any{
			map[string]any{"record_id": "rec1", "last_modified_time": modRec1.Load(), "fields": map[string]any{"标题": titleRec1.Load().(string)}},
		}
		if includeRec2.Load() {
			items = append(items, map[string]any{"record_id": "rec2", "last_modified_time": int64(1002), "fields": map[string]any{"标题": "标题2"}})
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := newBitableTestService(srv.URL)

	// 1) 首次全量
	gotRev, changed, fields, records, err := b.FetchGenericTableIncremental("app1", "tbl1", "", nil)
	if err != nil || gotRev != 10 || !changed || len(fields) != 1 || len(records) != 2 {
		t.Fatalf("首次同步失败: rev=%d changed=%v fields=%d recs=%d err=%v", gotRev, changed, len(fields), len(records), err)
	}
	if records[0].LastModifiedTime != 1001 || records[1].LastModifiedTime != 1002 {
		t.Fatalf("未记录 last_modified_time: %+v", records)
	}
	cache := &model.ListCache{Revision: gotRev, Fields: fields, Records: records, LastSyncedAt: time.Now()}

	// 2) revision 未变：只查 /tables，不查 /fields 和 /records
	gotRev, changed, _, _, err = b.FetchGenericTableIncremental("app1", "tbl1", "", cache)
	if err != nil || gotRev != 10 || changed {
		t.Fatalf("revision 一致应跳过拉取: rev=%d changed=%v err=%v", gotRev, changed, err)
	}
	if atomic.LoadInt32(&tablesCalls) != 2 || atomic.LoadInt32(&fieldsCalls) != 1 || atomic.LoadInt32(&recordsCalls) != 1 {
		t.Fatalf("调用次数不对: tables=%d fields=%d records=%d", tablesCalls, fieldsCalls, recordsCalls)
	}

	// 3) revision 递增，且仅 rec1 修改、rec2 删除
	rev.Store(11)
	modRec1.Store(2001)
	titleRec1.Store("标题1-更新")
	includeRec2.Store(false)
	gotRev, changed, fields, records, err = b.FetchGenericTableIncremental("app1", "tbl1", "", cache)
	if err != nil || gotRev != 11 || !changed || len(records) != 1 || records[0].Fields["标题"] != "标题1-更新" || records[0].LastModifiedTime != 2001 {
		t.Fatalf("增量更新结果不对: rev=%d changed=%v recs=%+v err=%v", gotRev, changed, records, err)
	}

	// 4) 验证未变更记录直接复用缓存对象字段（模拟缓存里已有某扩展值、远端时间戳未变时不重解析）
	rev.Store(12)
	records[0].Fields["标题"] = "本地缓存标识"
	cache = &model.ListCache{Revision: 11, Fields: fields, Records: records, LastSyncedAt: time.Now()}
	titleRec1.Store("远端若重解析会覆盖")
	gotRev, changed, _, reused, err := b.FetchGenericTableIncremental("app1", "tbl1", "", cache)
	if err != nil || gotRev != 12 || changed || len(reused) != 1 || reused[0].Fields["标题"] != "本地缓存标识" {
		t.Fatalf("相同 last_modified_time 应复用缓存记录: rev=%d changed=%v recs=%+v err=%v", gotRev, changed, reused, err)
	}
}

func TestGenericButtonLinks(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/bitable/v1/apps/app1/tables/tbl1/fields":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"field_name":"开始处理","type":3001,"ui_type":"Button"},{"field_name":"打开文档","type":0,"ui_type":"Button"}]}}`))
		case "/open-apis/bitable/v1/apps/app1/tables/tbl1/records/batch_get":
			var body struct {
				RecordIDs []string `json:"record_ids"`
				WithURL   bool     `json:"with_shared_url"`
			}
			if r.Method != http.MethodPost || r.Header.Get("Authorization") == "" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || len(body.RecordIDs) != 1 || body.RecordIDs[0] != "rec1" || !body.WithURL {
				t.Error("expected an authenticated lookup for one record")
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"records":[{"record_id":"rec1","shared_url":"https://team.feishu.cn/record/TestLink"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	cfg := newTestConfig(remote.URL)
	b := NewBitableService(newUserAuthedClient(cfg), cfg)
	fields, err := b.FetchGenericFields("app1", "tbl1")
	if err != nil || len(fields) != 2 || !fields[0].ReadOnly || !fields[1].ReadOnly {
		t.Fatalf("button schema = %+v, %v", fields, err)
	}
	item := genericListRecord(bitableRecordItem{RecordID: "rec1", Fields: map[string]any{
		"开始处理": map[string]any{"action": "workflow", "url": "https://example.com/webhook"},
		"打开文档": map[string]any{"action": "open_url", "url": "https://example.com/docs"},
	}}, genericFieldTypes(fields))
	if len(item.Fields) != 0 || item.Links["开始处理"] != "" || item.Links["打开文档"] != "https://example.com/docs" {
		t.Fatalf("button display values = %+v", item)
	}
	got, err := b.RecordShareURL("app1", "tbl1", "rec1")
	if err != nil || got != "https://team.feishu.cn/record/TestLink" {
		t.Fatalf("record link = %s, %v", got, err)
	}
}

func TestFetchGenericTableRowDeltaSearchAndDeleteFallback(t *testing.T) {
	var tenant, recordsCalls, searchCalls int32
	var rev atomic.Int64
	rev.Store(1)
	var rows atomic.Value
	rows.Store([]map[string]any{
		{"record_id": "rec1", "last_modified_time": int64(2000), "fields": map[string]any{"标题": "第一行", "最后更新时间": int64(2000)}},
		{"record_id": "rec2", "last_modified_time": int64(1000), "fields": map[string]any{"标题": "第二行", "最后更新时间": int64(1000)}},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenant))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"table_id": "tbl1", "name": "问题清单", "revision": rev.Load()},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/fields", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"field_name": "标题", "type": 1, "is_primary": true},
			map[string]any{"field_name": "最后更新时间", "type": 1002, "ui_type": "ModifiedTime"},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&recordsCalls, 1)
		items := rows.Load().([]map[string]any)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "total": len(items), "items": items}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tbl1/records/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var req struct {
			Sort []struct {
				FieldName string `json:"field_name"`
				Desc      bool   `json:"desc"`
			} `json:"sort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Sort) != 1 || req.Sort[0].FieldName != "最后更新时间" || !req.Sort[0].Desc {
			t.Fatalf("unexpected search payload: %+v err=%v", req, err)
		}
		atomic.AddInt32(&searchCalls, 1)
		items := rows.Load().([]map[string]any)
		// Reverse order (newest modified first) as Feishu sort desc returns.
		descItems := make([]map[string]any, len(items))
		for i := range items {
			descItems[i] = items[len(items)-1-i]
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "total": len(items), "items": descItems}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := newBitableTestService(srv.URL)

	// 1) Initial load uses /records (1 call).
	r1, changed, fields, recs, err := b.FetchGenericTableIncremental("app1", "tbl1", "", nil)
	if err != nil || !changed || r1 != 1 || len(recs) != 2 {
		t.Fatalf("initial sync failed: %v changed=%v len=%d", err, changed, len(recs))
	}
	cache := &model.ListCache{Revision: r1, Fields: fields, Records: recs, LastSyncedAt: time.Now()}

	// 2) Update rec2 + add rec3: uses /records/search ONLY (recordsCalls stays 1!).
	rev.Store(2)
	rows.Store([]map[string]any{
		{"record_id": "rec1", "last_modified_time": int64(2000), "fields": map[string]any{"标题": "第一行", "最后更新时间": int64(2000)}},
		{"record_id": "rec2", "last_modified_time": int64(3000), "fields": map[string]any{"标题": "第二行-已改", "最后更新时间": int64(3000)}},
		{"record_id": "rec3", "last_modified_time": int64(4000), "fields": map[string]any{"标题": "第三行-新增", "最后更新时间": int64(4000)}},
	})
	r2, changed2, _, recs2, err := b.FetchGenericTableIncremental("app1", "tbl1", "", cache)
	if err != nil || !changed2 || r2 != 2 || len(recs2) != 3 {
		t.Fatalf("delta sync failed: err=%v changed=%v rev=%d len=%d", err, changed2, r2, len(recs2))
	}
	if recs2[1].Fields["标题"] != "第二行-已改" || recs2[2].RecordID != "rec3" {
		t.Fatalf("delta merge mismatch: %+v", recs2)
	}
	if atomic.LoadInt32(&recordsCalls) != 1 || atomic.LoadInt32(&searchCalls) != 1 {
		t.Fatalf("expected /records=1 and /records/search=1, got records=%d search=%d", recordsCalls, searchCalls)
	}

	// 3) Delete rec1 (total drops 3 -> 2): automatically falls back to /records to reconcile deletion.
	rev.Store(3)
	cache2 := &model.ListCache{Revision: r2, Fields: fields, Records: recs2, LastSyncedAt: time.Now()}
	rows.Store([]map[string]any{
		{"record_id": "rec2", "last_modified_time": int64(3000), "fields": map[string]any{"标题": "第二行-已改", "最后更新时间": int64(3000)}},
		{"record_id": "rec3", "last_modified_time": int64(4000), "fields": map[string]any{"标题": "第三行-新增", "最后更新时间": int64(4000)}},
	})
	r3, changed3, _, recs3, err := b.FetchGenericTableIncremental("app1", "tbl1", "", cache2)
	if err != nil || !changed3 || r3 != 3 || len(recs3) != 2 || recs3[0].RecordID != "rec2" {
		t.Fatalf("deletion fallback failed: err=%v changed=%v recs=%+v", err, changed3, recs3)
	}
	if atomic.LoadInt32(&recordsCalls) != 2 {
		t.Fatalf("expected fallback to /records on deletion, got recordsCalls=%d", recordsCalls)
	}
}

func TestBitableClientTimeoutAnd1254607Backoff(t *testing.T) {
	c := NewClient(nil)
	if c.httpClient.Timeout < 60*time.Second {
		t.Fatalf("expected httpClient timeout >= 60s, got %s", c.httpClient.Timeout)
	}

	origBackoff := bitableRetryBackoff
	defer func() { bitableRetryBackoff = origBackoff }()
	var backoffs []int
	bitableRetryBackoff = func(attempt int) time.Duration {
		backoffs = append(backoffs, attempt)
		return time.Millisecond
	}

	var tenant int32
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			tenantHandler(&tenant)(w, r)
		case strings.HasSuffix(r.URL.Path, "/fields"):
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
				map[string]any{"field_name": "标题", "type": 1, "is_primary": true},
			}}})
		case strings.HasSuffix(r.URL.Path, "/records"):
			n := calls.Add(1)
			if n <= 2 {
				writeJSON(w, 400, map[string]any{"code": 1254607, "msg": "Data not ready, please try again later"})
				return
			}
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
				map[string]any{"record_id": "rec1", "fields": map[string]any{"标题": "ok"}},
			}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	b := newBitableTestService(srv.URL)
	_, recs, err := b.FetchGenericTable("app1", "tbl1", "")
	if err != nil || len(recs) != 1 || recs[0].RecordID != "rec1" {
		t.Fatalf("expected retry recovery after 1254607, got recs=%+v err=%v", recs, err)
	}
	if calls.Load() != 3 || len(backoffs) != 2 || backoffs[0] != 1 || backoffs[1] != 2 {
		t.Fatalf("unexpected retry sequence: calls=%d backoffs=%v", calls.Load(), backoffs)
	}
}
