package feishu

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"ibpc-workbench/config"
)

func TestExtractLinkRecordIDs(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want []string
	}{
		{map[string]any{"link_record_ids": []any{"r1", "r2", "r1"}}, []string{"r1", "r2"}},
		{[]any{map[string]any{"record_ids": []any{"r3", "r4"}, "text": "x"}}, []string{"r3", "r4"}},
		{[]any{map[string]any{"id": "r5"}, map[string]any{"record_id": "r6"}}, []string{"r5", "r6"}},
		{[]any{"r7", " "}, []string{"r7"}},
		{nil, nil},
	} {
		if got := extractLinkRecordIDs(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("extractLinkRecordIDs(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestResolveTaskTable_ByNameAndRequiredFields(t *testing.T) {
	var tenant int32
	hasConvField := true
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenant))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"table_id": "tblX", "name": "开发清单"},
			map[string]any{"table_id": "tblT", "name": "开发任务"},
		}}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblT/fields", func(w http.ResponseWriter, r *http.Request) {
		items := []any{map[string]any{"field_name": "关联开发项"}, map[string]any{"field_name": "任务名称"}}
		if hasConvField {
			items = append(items, map[string]any{"field_name": "会话ID"})
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := newBitableTestService(srv.URL)

	id, err := b.ResolveTaskTable(config.TaskTableConfig{})
	if err != nil || id != "tblT" {
		t.Fatalf("按表名解析: %q %v", id, err)
	}
	hasConvField = false
	if _, err := b.ResolveTaskTable(config.TaskTableConfig{}); !errors.Is(err, ErrTaskTableNotFound) {
		t.Fatalf("缺字段应返回 ErrTaskTableNotFound: %v", err)
	}
	if _, err := b.ResolveTaskTable(config.TaskTableConfig{TableName: "不存在"}); !errors.Is(err, ErrTaskTableNotFound) {
		t.Fatalf("表不存在应返回 ErrTaskTableNotFound: %v", err)
	}
	_ = atomic.LoadInt32(&tenant)
}

func TestCreateTaskTableRows_BodyAndIDs(t *testing.T) {
	var tenant int32
	var body map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenant))
	mux.HandleFunc("/open-apis/bitable/v1/apps/app1/tables/tblT/records/batch_create", func(w http.ResponseWriter, r *http.Request) {
		body = readBody(t, r)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"records": []any{
			map[string]any{"record_id": "recA"}, map[string]any{"record_id": "recB"},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := newBitableTestService(srv.URL)
	ids, err := b.CreateTaskTableRows("tblT", config.TaskTableConfig{}, []TaskTableWrite{
		{ConvID: "c1", Title: "T1", Creator: "李涛涛", Links: []string{"r1", "r2"}},
		{ConvID: "c2", Title: "T2"},
	})
	if err != nil || !slices.Equal(ids, []string{"recA", "recB"}) {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	recs := body["records"].([]any)
	f1 := recs[0].(map[string]any)["fields"].(map[string]any)
	if f1["会话ID"] != "c1" || f1["任务名称"] != "T1" || f1["发起人"] != "李涛涛" {
		t.Fatalf("字段 = %v", f1)
	}
	if links, ok := f1["关联开发项"].([]any); !ok || len(links) != 2 || links[0] != "r1" {
		t.Fatalf("关联应写为 record_id 数组: %v", f1["关联开发项"])
	}
	if _, has := f1["话题链接"]; has {
		t.Fatal("话题链接暂不写入")
	}
	f2 := recs[1].(map[string]any)["fields"].(map[string]any)
	if _, has := f2["发起人"]; has {
		t.Fatal("发起人为空时不写")
	}
}
