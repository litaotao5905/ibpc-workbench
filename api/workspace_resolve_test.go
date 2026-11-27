package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func TestWorkspaceResolveHTTP(t *testing.T) {
	const path = "/api/workspace/resolve"
	const body = `{"url":"https://outside.feishu.cn/drive/folder/fldExternal01?share=1#test","name":"外部目录"}`
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	res := do(mux, http.MethodPost, path, body, nil)
	var reply struct {
		Code int           `json:"code"`
		Data feishu.WSNode `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &reply); err != nil || res.Code != http.StatusOK ||
		reply.Code != 0 || reply.Data != (feishu.WSNode{Source: "drive", Kind: "folder", ObjType: "folder",
		Token: "fldExternal01", Name: "外部目录", URL: "https://outside.feishu.cn/drive/folder/fldExternal01", Expandable: true}) {
		t.Fatalf("mock resolve: %d %s (%v)", res.Code, res.Body, err)
	}
	if res = do(mux, http.MethodPost, path, `{"url":"https://example.org/docx/docExternal01"}`, nil); res.Code != http.StatusBadRequest ||
		!strings.Contains(res.Body.String(), "请输入有效的飞书链接") {
		t.Fatalf("invalid URL: %d %s", res.Code, res.Body)
	}
	if res = do(mux, http.MethodGet, path, "", nil); res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d %s", res.Code, res.Body)
	}

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-Workbench-Project", "unknown-project")
	res = httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown project: %d %s", res.Code, res.Body)
	}

	h.cfg.Server.Mock = false
	if res = do(mux, http.MethodPost, path, body, nil); res.Code != http.StatusUnauthorized ||
		!strings.Contains(res.Body.String(), `"need_auth":true`) {
		t.Fatalf("missing Feishu auth: %d %s", res.Code, res.Body)
	}

	h.assumeUser = nil
	if res = do(mux, http.MethodPost, path, body, nil); res.Code != http.StatusUnauthorized ||
		!strings.Contains(res.Body.String(), `"need_login":true`) {
		t.Fatalf("missing login: %d %s", res.Code, res.Body)
	}
}

func TestWorkspaceResolveHTTPFolderAccessErrors(t *testing.T) {
	h, mux, cleanup := newTestServer(t, &model.FeishuUserAuth{
		OpenID: model.SeedAdminOpenID, AccessToken: "test-user-token", ExpiresAt: time.Now().Add(time.Hour),
	})
	defer cleanup()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-user-token" {
			t.Errorf("unexpected authorization: %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/open-apis/drive/v1/metas/batch_query":
			fmt.Fprint(w, `{"code":0,"data":{"metas":[]}}`)
		case "/open-apis/drive/v1/files":
			if r.URL.Query().Get("folder_token") == "fldNeedsScope01" {
				fmt.Fprint(w, `{"code":99991679,"msg":"scope required"}`)
			} else {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":1061004,"msg":"cross tenant denied"}`)
			}
		default:
			t.Errorf("unexpected upstream request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	h.cfg.Server.Mock, h.cfg.Feishu.BaseURL = false, remote.URL

	for _, tt := range []struct {
		token, message string
		status         int
	}{
		{"fldNeedsScope01", `"need_scope":true`, http.StatusOK},
		{"fldExternal01", "飞书开放接口暂不支持读取此外部共享文件夹", http.StatusBadRequest},
	} {
		body := fmt.Sprintf(`{"url":"https://outside.feishu.cn/drive/folder/%s"}`, tt.token)
		res := do(mux, http.MethodPost, "/api/workspace/resolve", body, nil)
		if res.Code != tt.status || !strings.Contains(res.Body.String(), tt.message) {
			t.Errorf("%s: %d %s", tt.token, res.Code, res.Body)
		}
	}
}
