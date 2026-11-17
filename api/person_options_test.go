package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestPersonOptions_AuthFilterAndDedup(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:0", DataDir: dir, Mock: true},
		Feishu: config.FeishuConfig{AppID: "cli_mock", GroupChatID: "oc_mock", MyUserName: "李涛涛"},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Seed 通讯录 (including bot without OpenID which must be excluded, plus duplicate key entries)
	if err := store.SaveProjectMembers(map[string]model.UserProfileInfo{
		"呆呆鸟":     {Name: "呆呆鸟", Role: "AI 助手"},
		"王五":      {OpenID: "ou_wangwu_03", Name: "王五", Role: "产品经理", Email: "wangwu@example.com"},
		"ou_wang": {OpenID: "ou_wangwu_03", Name: "王五", Role: "产品经理", Email: "wangwu@example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	mc := memberCookie(t, h, testMemberOne, "成员甲")

	// Unauthenticated must be rejected
	if w := do(mux, http.MethodGet, "/api/person-options", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without cookie, got %d", w.Code)
	}

	// Member can query all candidates deduplicated by open_id
	w := do(mux, http.MethodGet, "/api/person-options", "", mc)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for member, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Options []model.PersonOption `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	seenID := map[string]int{}
	for _, opt := range resp.Data.Options {
		if opt.OpenID == "" || opt.Name == "呆呆鸟" {
			t.Fatalf("unexpected bot or empty open_id option: %+v", opt)
		}
		seenID[opt.OpenID]++
		if seenID[opt.OpenID] > 1 {
			t.Fatalf("duplicate open_id %s in options: %+v", opt.OpenID, resp.Data.Options)
		}
	}
	if seenID["ou_wangwu_03"] != 1 || seenID[testMemberOne] != 1 {
		t.Fatalf("missing expected users in options: %+v", resp.Data.Options)
	}

	// Filter query ?q=产品
	wQ := do(mux, http.MethodGet, "/api/person-options?q=%E4%BA%A7%E5%93%81", "", mc)
	if wQ.Code != http.StatusOK {
		t.Fatalf("filtered query failed: %d", wQ.Code)
	}
	var filtered struct {
		Data struct {
			Options []model.PersonOption `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wQ.Body.Bytes(), &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Data.Options) != 1 || filtered.Data.Options[0].OpenID != "ou_wangwu_03" {
		t.Fatalf("unexpected filtered options: %+v", filtered.Data.Options)
	}
}
