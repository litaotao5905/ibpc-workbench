package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestLists_PermissionsAndFlow(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberOne, "成员一")

	body := `{"name":"需求池","url":"https://u0vocx8xrmg.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o"}`
	if w := do(mux, http.MethodPost, "/api/lists", body, member); w.Code != http.StatusForbidden {
		t.Fatalf("成员不能新增: %d", w.Code)
	}
	w := do(mux, http.MethodPost, "/api/lists", body, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("管理员新增失败: %d %s", w.Code, w.Body.String())
	}
	id := str(getPath(t, w, "data", "list", "id"))
	if id == "" {
		t.Fatal("没有返回 id")
	}
	if w := do(mux, http.MethodGet, "/api/lists", "", member); w.Code != http.StatusOK {
		t.Fatalf("成员可读列表: %d", w.Code)
	}
	if w := do(mux, http.MethodPut, "/api/lists/"+id, `{"name":"改"}`, member); w.Code != http.StatusForbidden {
		t.Fatalf("成员不能修改: %d", w.Code)
	}
	if w := do(mux, http.MethodPost, "/api/lists-reorder", `{"ids":[]}`, member); w.Code != http.StatusForbidden {
		t.Fatalf("成员不能排序: %d", w.Code)
	}
	if w := do(mux, http.MethodDelete, "/api/lists/"+id, "", member); w.Code != http.StatusForbidden {
		t.Fatalf("成员不能删除: %d", w.Code)
	}
	w = do(mux, http.MethodPost, "/api/lists/"+id+"/sync?wait=1", "", member)
	if w.Code != http.StatusOK || str(getPath(t, w, "data", "last_error")) == "" {
		t.Fatalf("mock 下手工同步应返回错误信息: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodGet, "/api/lists/"+id+"/data", "", member); w.Code != http.StatusOK {
		t.Fatalf("读数据: %d", w.Code)
	}
	if w := do(mux, http.MethodPut, "/api/lists/"+id, `{"name":"改名"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("管理员修改: %d %s", w.Code, w.Body.String())
	}
	if w := do(mux, http.MethodDelete, "/api/lists/"+id, "", admin); w.Code != http.StatusOK {
		t.Fatalf("管理员删除: %d", w.Code)
	}
	if w := do(mux, http.MethodGet, "/api/lists/"+id+"/data", "", admin); w.Code != http.StatusNotFound {
		t.Fatalf("删除后应 404: %d", w.Code)
	}
}

func TestLists_WikiMissingScopePromptsReauth(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/open-apis/wiki/v2/spaces/get_node") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":99991679,"msg":"Unauthorized. required one of these privileges: [wiki:wiki, wiki:wiki:readonly]"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer remote.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{DataDir: dir},
		Feishu: config.FeishuConfig{BaseURL: remote.URL, AppID: "cli_test", AppSecret: "sec_test", GroupChatID: "oc_test"},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "tok-old", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(cfg, service.NewWorkbenchService(cfg, store))
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	body := `{"name":"问题清单","url":"https://u0vocx8xrmg.feishu.cn/wiki/Uoe0wFFZiibfPuk6RTYcJ1Zdnbb?table=tblzyWrbgF3tw3SB"}`
	w := do(mux, http.MethodPost, "/api/lists", body, nil)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"need_auth":true`) {
		t.Fatalf("expected 401 need_auth on 99991679 wiki scope error, got %d %s", w.Code, w.Body.String())
	}
}
