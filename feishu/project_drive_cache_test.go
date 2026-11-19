package feishu

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAppProjectDriveCacheHelpers(t *testing.T) {
	var tenantCalls, createCalls, listCalls, permCalls, uploadCalls int32
	var listFoundExisting atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/drive/explorer/v2/root_folder/meta", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer t-tenant" {
			t.Errorf("root meta auth = %q", got)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"token": "app_root_tok"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&listCalls, 1)
		if r.URL.Query().Get("folder_token") != "app_root_tok" {
			t.Errorf("unexpected folder_token = %q", r.URL.Query().Get("folder_token"))
		}
		if listFoundExisting.Load() {
			writeJSON(w, 200, map[string]any{
				"code": 0,
				"data": map[string]any{
					"files": []any{
						map[string]any{"token": "root_cache_tok", "name": ProjectCacheRootFolderName, "type": "folder", "url": "https://x.feishu.cn/drive/folder/root_cache_tok"},
					},
					"has_more": false,
				},
			})
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"files": []any{}, "has_more": false}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/create_folder", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&createCalls, 1)
		b := readBody(t, r)
		if b["folder_token"] != "app_root_tok" || b["name"] != ProjectCacheRootFolderName {
			t.Errorf("unexpected create_folder body: %+v", b)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"token": "root_cache_tok", "url": "https://x.feishu.cn/drive/folder/root_cache_tok"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/permissions/proj_fld_tok/members", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&permCalls, 1)
		if r.URL.Query().Get("type") != "folder" {
			t.Errorf("perm type = %q", r.URL.Query().Get("type"))
		}
		b := readBody(t, r)
		if b["member_type"] != "openchat" || b["member_id"] != "oc_proj_1" || b["perm"] != "view" {
			t.Errorf("unexpected perm body: %+v", b)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/upload_all", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&uploadCalls, 1)
		if got := r.Header.Get("Authorization"); got != "Bearer t-tenant" {
			t.Errorf("upload auth = %q", got)
		}
		_ = r.ParseMultipartForm(1 << 20)
		if r.FormValue("parent_node") != "proj_fld_tok" || r.FormValue("file_name") != "plan.pptx" {
			t.Errorf("unexpected upload form: parent=%q name=%q", r.FormValue("parent_node"), r.FormValue("file_name"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"file_token": "file_tok_9"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"metas": []any{map[string]any{"url": "https://x.feishu.cn/file/file_tok_9"}}}})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	im := NewIMService(NewClient(cfg), cfg)

	rootTok, err := im.GetAppDriveRootFolderToken()
	if err != nil || rootTok != "app_root_tok" {
		t.Fatalf("rootTok = %q err=%v", rootTok, err)
	}
	tok, u, err := im.EnsureAppDriveFolder(rootTok, ProjectCacheRootFolderName)
	if err != nil || tok != "root_cache_tok" || u == "" {
		t.Fatalf("EnsureAppDriveFolder create: tok=%q url=%q err=%v", tok, u, err)
	}
	if atomic.LoadInt32(&createCalls) != 1 {
		t.Fatalf("expected 1 create_folder, got %d", createCalls)
	}

	listFoundExisting.Store(true)
	tok2, _, err := im.EnsureAppDriveFolder(rootTok, ProjectCacheRootFolderName)
	if err != nil || tok2 != "root_cache_tok" || atomic.LoadInt32(&createCalls) != 1 {
		t.Fatalf("expected existing folder reuse without recreate: tok2=%q creates=%d err=%v", tok2, createCalls, err)
	}

	if err := im.GrantAppDriveFolderChatView("proj_fld_tok", "oc_proj_1"); err != nil {
		t.Fatalf("GrantAppDriveFolderChatView: %v", err)
	}
	ftok, err := im.UploadAppDriveFile("proj_fld_tok", "plan.pptx", []byte("ppt-bytes"))
	if err != nil || ftok != "file_tok_9" {
		t.Fatalf("UploadAppDriveFile: tok=%q err=%v", ftok, err)
	}
	furl, err := im.AppDriveMetaURL(ftok, "file")
	if err != nil || furl != "https://x.feishu.cn/file/file_tok_9" {
		t.Fatalf("AppDriveMetaURL: url=%q err=%v", furl, err)
	}
	if permCalls != 1 || uploadCalls != 1 || listCalls != 2 {
		t.Fatalf("unexpected call counts: perm=%d upload=%d list=%d", permCalls, uploadCalls, listCalls)
	}
}
