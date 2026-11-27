package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func TestProjectDriveCache_SingleSharedFolderAndDeduplicatedLazyMirror(t *testing.T) {
	var createCalls, permCalls, imDownloadCalls, appUploadCalls, userUploadCalls int32
	var denyAppDrive atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-app-tok", "expire": 7200})
	})
	mux.HandleFunc("/open-apis/drive/explorer/v2/root_folder/meta", func(w http.ResponseWriter, r *http.Request) {
		if denyAppDrive.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":99991679,"msg":"Unauthorized. required [drive:drive]"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"token": "app_root"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"files": []any{}, "has_more": false}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/create_folder", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Authorization") == "Bearer t-user-tok" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"token": "user_fallback_fld"}})
			return
		}
		n := atomic.AddInt32(&createCalls, 1)
		tok := "shared_root_fld"
		if n > 1 {
			tok = "shared_proj_fld"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"token": tok, "url": "https://x.feishu.cn/drive/folder/" + tok}})
	})
	mux.HandleFunc("/open-apis/drive/v1/permissions/shared_proj_fld/members", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&permCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/upload_all", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer t-user-tok" {
			atomic.AddInt32(&userUploadCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"file_token": "user_file_1"}})
			return
		}
		n := atomic.AddInt32(&appUploadCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"file_token": "app_file_" + string(rune('0'+n))}})
	})
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RequestDocs []struct {
				DocToken string `json:"doc_token"`
			} `json:"request_docs"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		tok := body.RequestDocs[0].DocToken
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"metas": []any{map[string]any{"url": "https://x.feishu.cn/file/" + tok}}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_root_1/reply", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_sent_1"}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_im_1/resources/file_im_1", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&imDownloadCalls, 1)
		_, _ = w.Write([]byte("PPTX_CONTENT"))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:0", DataDir: dir},
		Feishu: config.FeishuConfig{BaseURL: srv.URL, AppID: "cli_test", AppSecret: "sec_test", GroupChatID: "oc_default_group", MyUserName: "李涛涛"},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: testAdmin.OpenID, AccessToken: "t-user-tok", ExpiresAt: time.Now().Add(time.Hour),
		RefreshToken: "rt", RefreshExpireAt: time.Now().Add(24 * time.Hour), AuthType: "oauth", AuthorizedAt: time.Now(),
	})
	svc := NewWorkbenchService(cfg, store)
	_ = store.AddConversation(&model.Conversation{ID: "conv_1", RootMessageID: "om_root_1", Status: "active"})
	_, _ = store.MergeConversationMessages("conv_1", []*model.Message{
		{ID: "om_im_1", FeishuMsgID: "om_im_1", SenderType: "user", MsgType: "file", Content: "[📎 report.pptx](feishu-res://file/om_im_1/file_im_1?name=report.pptx)"},
	})

	// 1. SendMixed uploads twice; root + project folder should be created once total, permission granted once.
	if _, _, err := svc.SendMixed(testAdmin, "conv_1", "设计方案", []UploadFile{{Name: "a.docx", Data: []byte("doc1")}}, nil); err != nil {
		t.Fatalf("first SendMixed failed: %v", err)
	}
	if _, _, err := svc.SendMixed(testAdmin, "conv_1", "补充", []UploadFile{{Name: "b.xlsx", Data: []byte("xls1")}}, nil); err != nil {
		t.Fatalf("second SendMixed failed: %v", err)
	}
	if createCalls != 2 || permCalls != 1 || appUploadCalls != 2 {
		t.Fatalf("unexpected counts after 2 sends: creates=%d perms=%d uploads=%d", createCalls, permCalls, appUploadCalls)
	}

	// 2. Saving project basic settings preserves saved DriveCacheFolderToken/URL.
	proj := svc.GetProject("default")
	if proj.DriveCacheFolderToken != "shared_proj_fld" || proj.DriveCacheFolderURL == "" {
		t.Fatalf("expected persisted project folder metadata, got %+v", proj)
	}
	if err := svc.SaveProject(testAdmin, &model.Project{ID: "default", Name: proj.Name, Description: "updated desc", GroupChatID: "oc_default_group"}); err != nil {
		t.Fatal(err)
	}
	if after := svc.GetProject("default"); after.DriveCacheFolderToken != "shared_proj_fld" || after.Description != "updated desc" {
		t.Fatalf("SaveProject wiped DriveCacheFolderToken: %+v", after)
	}

	// 3. Concurrent clicks on an IM file mirror once (singleflight) and cache result cleanly.
	var wg sync.WaitGroup
	urls := make([]string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			u, rErr := svc.ResolveMessageFileFeishuURL(testAdmin.OpenID, "conv_1", "om_im_1", "file_im_1", "report.pptx")
			if rErr != nil {
				t.Errorf("concurrent resolve %d err: %v", idx, rErr)
			}
			urls[idx] = u
		}(i)
	}
	wg.Wait()
	for i, u := range urls {
		if u == "" || u != urls[0] {
			t.Fatalf("concurrent URL mismatch [%d]=%q vs %q", i, u, urls[0])
		}
	}
	if imDownloadCalls != 1 || appUploadCalls != 3 {
		t.Fatalf("expected 1 IM download & 1 lazy upload across 4 concurrent clicks, got dl=%d up=%d", imDownloadCalls, appUploadCalls)
	}

	// 4. Cross-conversation spoofing still fails with ErrResourceNotFound.
	if _, err := svc.ResolveMessageFileFeishuURL(testAdmin.OpenID, "conv_other", "om_im_1", "file_im_1", "report.pptx"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("expected ErrResourceNotFound on cross-conv access, got %v", err)
	}

	// 5. Fallback to sender's personal Drive when app Drive returns 99991679 on a fresh project without shared folder.
	denyAppDrive.Store(true)
	_ = svc.accountStore.SetDriveCacheFolder(appProjectCacheRootKey, "")
	_ = svc.projectStore.SetProjectDriveCacheFolder("default", "", "")
	if _, _, err := svc.SendMixed(testAdmin, "conv_1", "兜底", []UploadFile{{Name: "c.pptx", Data: []byte("ppt2")}}, nil); err != nil {
		t.Fatalf("expected fallback upload on app permission error, got %v", err)
	}
	if userUploadCalls != 1 {
		t.Fatalf("expected 1 fallback user Drive upload, got %d", userUploadCalls)
	}
}

func TestSameNameProjectsUseDistinctDriveFolders(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	folders := map[string]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			w.Write([]byte(`{"code":0,"tenant_access_token":"bot","expire":7200}`))
			return
		case "/open-apis/drive/v1/files":
			files := []map[string]string{}
			for name, token := range folders {
				files = append(files, map[string]string{"name": name, "token": token, "type": "folder"})
			}
			data = map[string]any{"files": files}
		case "/open-apis/drive/v1/files/create_folder":
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			tok := fmt.Sprintf("folder_%d", len(folders)+1)
			folders[body["name"]] = tok
			data = map[string]string{"token": tok, "url": "https://example.feishu.cn/drive/folder/" + tok}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer upstream.Close()
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = upstream.URL
	cfg.Feishu.AppSecret = "secret"
	if err := svc.accountStore.SetDriveCacheFolder(appProjectCacheRootKey, "cache_root"); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]bool{}
	for _, id := range []string{"proj_first", "proj_second"} {
		if err := svc.projectStore.SaveProject(&model.Project{ID: id, Name: "same"}); err != nil {
			t.Fatal(err)
		}
		child, _, err := svc.ProjectService(id)
		if err != nil {
			t.Fatal(err)
		}
		tok, _, err := child.EnsureProjectDriveCacheFolder()
		if err != nil || tok == "" || tokens[tok] {
			t.Fatalf("project %s folder %q: %v", id, tok, err)
		}
		tokens[tok] = true
		if again, _, err := child.EnsureProjectDriveCacheFolder(); err != nil || again != tok {
			t.Fatal("folder mapping lost", err)
		}
	}
}
