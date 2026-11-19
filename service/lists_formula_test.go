package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func TestUpdateListRecord_FormulaReadBackAndClear(t *testing.T) {
	svc, store := newMockService(t)
	var formula atomic.Value
	formula.Store("蓝筹-更新后标题")

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-tok", "expire": 7200})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/appF/tables", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"items": []any{map[string]any{"table_id": "tblF", "name": "问题清单", "revision": int64(5)}},
		}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/appF/tables/tblF/records/rec1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/appF/tables/tblF/records/batch_get", func(w http.ResponseWriter, r *http.Request) {
		fval := formula.Load().(string)
		fields := map[string]any{"问题简述": "更新后标题"}
		if fval != "" {
			fields["详细信息"] = map[string]any{"type": 1, "value": []any{map[string]any{"type": "text", "text": fval}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"records": []any{
				map[string]any{
					"record_id":          "rec1",
					"last_modified_time": int64(1794590000),
					"fields":             fields,
				},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := &config.AppConfig{
		Feishu: config.FeishuConfig{AppID: "cli_test", AppSecret: "sec_test", BaseURL: srv.URL},
	}
	svc.bitableService = feishu.NewBitableService(feishu.NewClient(cfg), cfg)

	def, err := store.CreateListDef(model.ListDef{Name: "问题清单", AppToken: "appF", TableID: "tblF", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "详细信息", Type: 20},
		{Name: "问题简述", Type: 1},
	}
	if err := store.SaveListData(def.ID, fields, []model.ListRecord{
		{RecordID: "rec1", Fields: map[string]string{"详细信息": "蓝筹-原标题", "问题简述": "原标题"}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	updated, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"问题简述": "更新后标题"})
	if err != nil {
		t.Fatalf("UpdateListRecord failed: %v", err)
	}
	if updated.Fields["详细信息"] != "蓝筹-更新后标题" {
		t.Fatalf("expected updated formula in response, got %+v", updated.Fields)
	}
	if c := store.GetListCache(def.ID); c.Records[0].Fields["详细信息"] != "蓝筹-更新后标题" {
		t.Fatalf("expected updated formula in cache, got %+v", c.Records[0].Fields)
	}

	// Clearing source field clears cached formula when batch_get evaluates it empty.
	formula.Store("")
	cleared, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{"问题简述": ""})
	if err != nil {
		t.Fatalf("UpdateListRecord clear failed: %v", err)
	}
	if cleared.Fields["详细信息"] != "" {
		t.Fatalf("expected cleared formula in response, got %+v", cleared.Fields)
	}
	if c := store.GetListCache(def.ID); c.Records[0].Fields["详细信息"] != "" {
		t.Fatalf("expected cleared formula in cache, got %+v", c.Records[0].Fields)
	}
}
