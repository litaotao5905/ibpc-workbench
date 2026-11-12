package api

import (
	"net/http"
	"testing"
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
