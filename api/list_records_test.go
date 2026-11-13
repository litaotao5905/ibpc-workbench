package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestListRecordCreateAndAIAssist(t *testing.T) {
	const token = "2030be93-b8fa-4d3b-90e2-bec1aa7c5912"
	var creates atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chat/completions":
			var input struct{ Messages []service.ChatMessage }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) != 2 ||
				!strings.Contains(input.Messages[1].Content, "高") || strings.Contains(input.Messages[1].Content, "公式列") {
				t.Errorf("unexpected AI input: %+v %v", input, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
				"content": "```json\n{\"标题\":\"出错\",\"数量\":12,\"日期\":\"2026-11-13\",\"优先级\":\"无效\",\"公式列\":\"忽略\"}\n```",
			}}}})
		case "/open-apis/bitable/v1/apps/base123/tables/tbl123/records":
			creates.Add(1)
			var req struct{ Fields map[string]any }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost ||
				r.URL.Query().Get("client_token") != token || r.Header.Get("Authorization") != "Bearer mock-personal" ||
				req.Fields["标题"] != "出错" || req.Fields["数量"] != float64(12) || req.Fields["优先级"] != "高" {
				t.Errorf("unexpected record request: %s %s %+v %v", r.Method, r.URL, req, err)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"record":{"record_id":"rec_created","fields":{"标题":"出错","数量":12,"优先级":"高"}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{Server: config.ServerConfig{DataDir: dir}, Feishu: config.FeishuConfig{BaseURL: remote.URL}}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "mock-personal", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "test-key", Model: "test"}); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "需求", Editable: true, AppToken: "base123", TableID: "tbl123"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "标题", Type: 1}, {Name: "数量", Type: 2}, {Name: "日期", Type: 5},
		{Name: "优先级", Type: 3, Options: []string{"高", "低"}}, {Name: "公式列", Type: 20, ReadOnly: true},
	}
	if err := store.SaveListData(list.ID, fields, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	path := "/api/lists/" + list.ID

	w := do(mux, http.MethodPost, path+"/ai-assist", `{"text":"数量 12，优先级高，标题出错"}`, nil)
	if w.Code != http.StatusOK || str(getPath(t, w, "data", "fields", "标题")) != "出错" ||
		str(getPath(t, w, "data", "fields", "数量")) != "12" || strings.Contains(w.Body.String(), "公式列") ||
		str(getPath(t, w, "data", "fields", "日期")) != "2026-11-13" || strings.Contains(w.Body.String(), "优先级") || creates.Load() != 0 {
		t.Fatalf("unexpected AI draft response: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"fields":{"公式列":"只读"}}`, `{"fields":{"数量":"NaN"}}`, `{"fields":{"优先级":"无效"}}`} {
		if w := do(mux, http.MethodPost, path+"/records", body, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid field status: %d %s", w.Code, w.Body.String())
		}
	}
	for i := 0; i < 2; i++ {
		body := `{"client_token":"` + token + `","fields":{"标题":"出错","数量":"12","优先级":"高"}}`
		w := do(mux, http.MethodPost, path+"/records", body, nil)
		if w.Code != http.StatusCreated || str(getPath(t, w, "data", "record", "record_id")) != "rec_created" {
			t.Fatalf("create record: %d %s", w.Code, w.Body.String())
		}
	}
	cache := store.GetListCache(list.ID)
	if creates.Load() != 2 || len(cache.Records) != 1 || cache.Records[0].Fields["数量"] != "12" {
		t.Fatalf("unexpected cached records: %+v", cache.Records)
	}
	if _, err := store.UpdateListDef(list.ID, func(def *model.ListDef) { def.Editable = false }); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"/records", "/ai-assist"} {
		if w := do(mux, http.MethodPost, path+endpoint, `{}`, nil); w.Code != http.StatusForbidden {
			t.Fatalf("read-only list: %d %s", w.Code, w.Body.String())
		}
	}
}
