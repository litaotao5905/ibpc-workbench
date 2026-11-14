package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
