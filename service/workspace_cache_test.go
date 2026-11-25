package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func TestWorkspaceCacheUsesCurrentUserAndPersists(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	var calls atomic.Int32
	var deny atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if deny.Load() {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		name := r.Header.Get("Authorization")
		if r.URL.Query().Get("folder_token") != "folder-a" || name == "" {
			t.Errorf("unexpected workspace request %s, %q", r.URL, name)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"files": []map[string]string{{"name": name, "type": "docx", "token": "file-a"}},
		}})
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL = remote.URL
	a, b := Actor{OpenID: "user-a"}, Actor{OpenID: "user-b"}
	for _, actor := range []Actor{a, b} {
		if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: actor.OpenID, AccessToken: actor.OpenID, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	browse := func(actor Actor, refresh bool) (storage.WorkspacePage, bool, error) {
		return svc.BrowseCachedWorkspace(ctx, actor, "drive", "", "folder-a", "", refresh, refresh)
	}
	if _, pending, err := browse(a, false); !pending || err != nil {
		t.Fatalf("cold cache: pending=%v err=%v", pending, err)
	}
	page, pending, err := browse(a, true)
	if err != nil || pending || len(page.Nodes) != 1 || page.Nodes[0].Name != "Bearer user-a" || page.UpdatedAt.IsZero() {
		t.Fatalf("first user: %+v pending=%v err=%v", page, pending, err)
	}
	before := calls.Load()
	if page, pending, err := browse(a, false); err != nil || pending || len(page.Nodes) != 1 || calls.Load() != before {
		t.Fatalf("cached read accessed Feishu: %+v pending=%v err=%v", page, pending, err)
	}
	if page, _, err := browse(b, true); err != nil || len(page.Nodes) != 1 || page.Nodes[0].Name != "Bearer user-b" {
		t.Fatalf("second user: %+v err=%v", page, err)
	}

	reopened, err := storage.NewWorkspaceCacheStore(cfg.Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	key := storage.WorkspaceDirectory{OpenID: a.OpenID, Source: "drive", Parent: "folder-a"}
	if page, ok := reopened.Get(key); !ok || page.Nodes[0].Name != "Bearer user-a" {
		t.Fatalf("reopened cache: %+v", page)
	}
	deny.Store(true)
	if _, _, err := browse(a, true); !feishu.IsPermissionError(err) {
		t.Fatalf("permission refresh: %v", err)
	}
	if page, pending, err := browse(a, false); !feishu.IsPermissionError(err) || pending || len(page.Nodes) != 0 {
		t.Fatalf("permission denied served stale data: %+v pending=%v err=%v", page, pending, err)
	}
	if _, _, err := browse(Actor{OpenID: "unauthorized"}, false); !errors.Is(err, feishu.ErrUserAuthRequired) {
		t.Fatalf("missing user authorization: %v", err)
	}
}

func TestWorkspaceCacheWarmsPrivateLinksInTheirProject(t *testing.T) {
	root, store, cfg := newMockServiceWithCfg(t)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer viewer-a" || r.URL.Query().Get("folder_token") != "personal_folder" {
			t.Errorf("unexpected warm-up request: %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"files":[]}}`))
	}))
	defer remote.Close()
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = remote.URL

	project := &model.Project{Name: "预热测试项目", GroupChatID: "oc_workspace_warm", MemberIDs: []string{"viewer-a"}}
	if err := root.SaveProject(testAdmin, project); err != nil {
		t.Fatal(err)
	}
	ws, _, err := root.ProjectService(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"viewer-a", "former-member"} {
		if _, err := store.UpsertWorkbenchUser(user, user, model.RoleMember); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveUserAuth(&model.FeishuUserAuth{
			OpenID: user, AccessToken: user, ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ws.AddWorkspaceLink(Actor{OpenID: user}, "project", model.WorkspaceLink{
			Source: "drive", Kind: "folder", Name: "个人目录", Token: "personal_folder",
		}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	root.syncWorkspaceCache(ctx)

	key := storage.WorkspaceDirectory{OpenID: "viewer-a", Source: "drive", Parent: "personal_folder"}
	if _, ok := ws.workspaceCache.Get(key); !ok {
		t.Fatal("personal directory was not warmed in the selected project")
	}
	if _, ok := root.workspaceCache.Get(key); ok {
		t.Fatal("personal directory was warmed in the wrong project")
	}
	key.OpenID = "former-member"
	if _, ok := ws.workspaceCache.Get(key); ok {
		t.Fatal("directory was warmed for an account without project access")
	}
}
