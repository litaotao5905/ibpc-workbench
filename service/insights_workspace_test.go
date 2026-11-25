package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

func TestInsightWorkspaceLinksForViewer(t *testing.T) {
	svc, store, _ := newMockServiceWithCfg(t)
	global := model.WorkspaceLink{
		Source: "drive", Kind: "file", Token: "doc_shared01", ObjType: "docx",
		Name: "全局项目规则", URL: "https://team.feishu.cn/docx/doc_shared01",
	}
	if err := svc.AddProjectGlobalLink(testAdmin, "default", global); err != nil {
		t.Fatal(err)
	}
	duplicate := global
	duplicate.Name, duplicate.URL = "个人重复链接", ""
	a := model.WorkspaceLink{Source: "wiki", Kind: "space", SpaceID: "space_user_a", Name: "甲的资料", IsGlobal: true}
	b := model.WorkspaceLink{Source: "drive", Kind: "file", Token: "doc_user_b01", Name: "乙的资料"}
	for _, input := range []struct {
		user, scope string
		link        model.WorkspaceLink
	}{
		{"viewer-a", "project", duplicate},
		{"viewer-a", "project", a},
		{"viewer-a", "conv:private", b},
		{"viewer-b", "project", b},
	} {
		if _, err := store.AddWorkspaceLink(input.user, input.scope, input.link); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		user  string
		names []string
	}{
		{"viewer-a", []string{global.Name, a.Name}},
		{"viewer-b", []string{global.Name, b.Name}},
		{"viewer-c", []string{global.Name}},
	} {
		got := svc.InsightWorkspaceLinksForViewer(tc.user)
		names := make([]string, 0, len(got))
		for i, item := range got {
			names = append(names, item.Name)
			if item.IsGlobal != (i == 0) {
				t.Errorf("%s: incorrect scope for %+v", tc.user, item)
			}
		}
		if !slices.Equal(names, tc.names) || got[0].URL != global.URL {
			t.Fatalf("%s: got %+v, want %v with the canonical URL", tc.user, got, tc.names)
		}
	}
	if _, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "drive", b.Token, ""); !errors.Is(err, errInsightWorkspaceUnbound) {
		t.Fatalf("another viewer's link was accepted: %v", err)
	}
	ds, err := svc.BuildInsightDatasetForViewer("viewer-a", true)
	if err != nil || !ds.WorkspaceOAuthReady || len(ds.WorkspaceLinks) != 2 ||
		ds.WorkspaceLinks[0].Scope != "global" || ds.WorkspaceLinks[1].Scope != "personal_project" {
		t.Fatalf("unexpected workspace overview: %+v, %v", ds.WorkspaceLinks, err)
	}
}

func replyInsightFeishu(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data}); err != nil {
		t.Error(err)
	}
}

func replyInsightDoc(t *testing.T, w http.ResponseWriter, path, token, text string) bool {
	t.Helper()
	base := "/open-apis/docx/v1/documents/" + token
	switch path {
	case base:
		replyInsightFeishu(t, w, map[string]any{"document": map[string]any{"document_id": token, "revision_id": 1}})
	case base + "/raw_content":
		replyInsightFeishu(t, w, map[string]any{"content": text})
	default:
		return false
	}
	return true
}

func TestInsightWorkspaceDriveProofAndRedaction(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	const root, sub, doc, sheet = "folder_global", "folder_sub01", "realDocToken01", "sheet_token01"
	const outside, bearer, extra = "externalDoc01", "viewer-personal-auth-79", "sensitive two-word value"
	if err := svc.AddProjectGlobalLink(testAdmin, "default", model.WorkspaceLink{
		Source: "drive", Kind: "folder", Token: root, Name: "项目资料",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: "viewer-a", AccessToken: bearer, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var bodyReads atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearer {
			t.Errorf("request did not use the viewer's authorization")
		}
		if strings.HasSuffix(r.URL.Path, "/raw_content") {
			bodyReads.Add(1)
		}
		raw := "验收口径每周三确认。\n\"api_key\": \"" + extra + "\"\n" + bearer + "\n" + strings.Repeat("验", 12100)
		if replyInsightDoc(t, w, r.URL.Path, doc, raw) {
			return
		}
		if r.URL.Path != "/open-apis/drive/v1/files" {
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		switch q.Get("folder_token") {
		case root:
			if q.Get("page_token") == "page2" {
				replyInsightFeishu(t, w, map[string]any{"files": []map[string]any{{"token": sheet, "type": "sheet"}}})
				return
			}
			replyInsightFeishu(t, w, map[string]any{
				"files": []map[string]any{
					{"token": sub, "type": "folder", "name": "详细规格"},
					{"token": "shortcut0001", "type": "shortcut", "shortcut_info": map[string]string{"target_token": outside, "target_type": "docx"}},
				}, "has_more": true, "next_page_token": "page2",
			})
		case sub:
			replyInsightFeishu(t, w, map[string]any{"files": []map[string]string{
				{"token": doc, "type": "docx", "name": "验收方案", "url": "https://team.feishu.cn/docx/" + doc + "?access_token=sensitive-url"},
			}})
		default:
			t.Errorf("listed an unbound folder: %q", q.Get("folder_token"))
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL, cfg.Server.Mock = remote.URL, false

	nodes, err := svc.ListInsightWorkspaceFiles(context.Background(), "viewer-a", "", "", "")
	if err != nil || len(nodes) != 2 || nodes[0].Token != root || nodes[1].Token != sub || nodes[1].ParentToken != root {
		t.Fatalf("top-level nodes: %+v, %v", nodes, err)
	}
	nodes, err = svc.ListInsightWorkspaceFiles(context.Background(), "viewer-a", "drive", "", sub)
	if err != nil || len(nodes) != 1 || nodes[0].Token != doc || strings.Contains(nodes[0].URL, "?") {
		t.Fatalf("nested nodes: %+v, %v", nodes, err)
	}
	content, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "drive", doc, "")
	if err != nil || content.Title != "验收方案" || !strings.Contains(content.Text, "验收口径每周三确认") ||
		!strings.Contains(content.Text, "已隐藏") || strings.Contains(content.Text, extra) ||
		strings.Contains(content.Text, bearer) || !content.Truncated || utf8.RuneCountInString(content.Text) > 12000 {
		t.Fatalf("unexpected sanitized content: %q, truncated=%v, err=%v", InsightTrimRunes(content.Text, 90), content.Truncated, err)
	}
	for _, token := range []string{outside, "arbitraryDoc01"} {
		if _, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "drive", token, ""); !errors.Is(err, errInsightWorkspaceUnbound) {
			t.Errorf("accepted unbound file %s: %v", token, err)
		}
	}
	if _, err := svc.ListInsightWorkspaceFiles(context.Background(), "viewer-a", "drive", "", "arbitraryFolder"); !errors.Is(err, errInsightWorkspaceUnbound) {
		t.Errorf("accepted unbound directory: %v", err)
	}
	if _, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "drive", sheet, ""); err == nil || !strings.Contains(err.Error(), "当前节点类型为 sheet") {
		t.Errorf("unsupported type or pagination: %v", err)
	}
	if got := bodyReads.Load(); got != 1 {
		t.Fatalf("raw document requests = %d, want 1", got)
	}
}

func TestInsightWorkspaceWikiSpaceAndNodeProof(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	const space, second = "1234567890123456", "2345678901234567"
	const spaceChild, root, leaf, outsider = "wik_spacechild", "wik_noderoot", "wik_nodeleaf", "wik_unbound01"
	const spaceDoc, leafDoc = "doc_spacechild", "doc_nodeleaf"
	for _, link := range []model.WorkspaceLink{
		{Source: "wiki", Kind: "space", SpaceID: space, Name: "项目知识库"},
		{Source: "wiki", Kind: "node", Token: root, SpaceID: second, Name: "专项资料"},
	} {
		if err := svc.AddProjectGlobalLink(testAdmin, "default", link); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: "viewer-a", AccessToken: "viewer-a-token", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	wiki := map[string]memoryWikiNode{
		spaceChild: {SpaceID: space, Token: spaceChild, ObjType: "docx", ObjToken: spaceDoc, Title: "项目规则"},
		root:       {SpaceID: second, Token: root, ObjType: "docx", ObjToken: "doc_noderoot", Title: "专项资料", HasChild: true},
		leaf:       {SpaceID: second, Token: leaf, Parent: root, ObjType: "docx", ObjToken: leafDoc, Title: "专项设计"},
		outsider:   {SpaceID: second, Token: outsider, ObjType: "docx", ObjToken: "doc_unbound01"},
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer viewer-a-token" {
			t.Errorf("request did not use the viewer's authorization")
		}
		switch path := r.URL.Path; path {
		case "/open-apis/wiki/v2/spaces/get_node":
			replyInsightFeishu(t, w, map[string]any{"node": wiki[r.URL.Query().Get("token")]})
		case "/open-apis/wiki/v2/spaces/" + space:
			replyInsightFeishu(t, w, map[string]any{"space": map[string]string{"space_id": space}})
		case "/open-apis/wiki/v2/spaces/" + space + "/nodes":
			replyInsightFeishu(t, w, map[string]any{"items": []memoryWikiNode{wiki[spaceChild]}})
		case "/open-apis/wiki/v2/spaces/" + second + "/nodes":
			if r.URL.Query().Get("parent_node_token") != root {
				t.Errorf("listed unbound Wiki directory: %s", r.URL)
				http.NotFound(w, r)
				return
			}
			replyInsightFeishu(t, w, map[string]any{"items": []memoryWikiNode{wiki[leaf], wiki[outsider]}})
		default:
			if !replyInsightDoc(t, w, path, spaceDoc, "工作区规则正文") && !replyInsightDoc(t, w, path, leafDoc, "专项设计正文") {
				t.Errorf("unexpected endpoint: %s", path)
				http.NotFound(w, r)
			}
		}
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL, cfg.Server.Mock = remote.URL, false

	nodes, err := svc.ListInsightWorkspaceFiles(context.Background(), "viewer-a", "", "", "")
	if err != nil || len(nodes) != 4 || nodes[2].Token != spaceChild || nodes[3].Token != leaf {
		t.Fatalf("wiki top-level nodes: %+v, %v", nodes, err)
	}
	for _, tc := range []struct{ node, space, title, body string }{
		{spaceChild, space, "项目规则", "工作区规则正文"},
		{leaf, "", "专项设计", "专项设计正文"},
	} {
		content, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "wiki", tc.node, tc.space)
		if err != nil || content.Title != tc.title || content.Text != tc.body || !strings.HasSuffix(content.URL, "/wiki/"+tc.node) {
			t.Errorf("wiki read: %+v, %v", content, err)
		}
	}
	for _, tc := range []struct{ space, node string }{{second, outsider}, {space, leaf}, {second, ""}} {
		if _, err := svc.ListInsightWorkspaceFiles(context.Background(), "viewer-a", "wiki", tc.space, tc.node); !errors.Is(err, errInsightWorkspaceUnbound) {
			t.Errorf("accepted unbound Wiki directory (%s, %s): %v", tc.space, tc.node, err)
		}
	}
	if _, err := svc.ReadInsightWorkspaceFile(context.Background(), "viewer-a", "wiki", outsider, second); !errors.Is(err, errInsightWorkspaceUnbound) {
		t.Errorf("accepted an unbound sibling: %v", err)
	}
}

func TestInsightWorkspaceOAuthWarningAndErrors(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	if err := store.DeleteListDef(model.DevListID); err != nil {
		t.Fatal(err)
	}
	const folder = "folder_private01"
	if err := svc.AddProjectGlobalLink(testAdmin, "default", model.WorkspaceLink{Source: "drive", Kind: "folder", Token: folder, Name: "项目资料"}); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/open-apis/drive/v1/files" || r.Header.Get("Authorization") != "Bearer remotely-revoked" {
			t.Errorf("unexpected request for missing/expired grant: %s", r.URL.Path)
		}
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer remote.Close()
	cfg.Feishu.BaseURL, cfg.Server.Mock = remote.URL, false
	for _, tc := range []struct {
		user, token string
		expires     time.Time
		want        error
		warn        bool
	}{
		{user: "missing", want: feishu.ErrUserAuthRequired, warn: true},
		{user: "expired", token: "expired-token", expires: time.Now().Add(-time.Hour), want: feishu.ErrUserAuthExpired, warn: true},
		{user: "revoked", token: "remotely-revoked", expires: time.Now().Add(time.Hour), want: feishu.ErrUserAuthExpired},
	} {
		if tc.token != "" {
			if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: tc.user, AccessToken: tc.token, ExpiresAt: tc.expires}); err != nil {
				t.Fatal(err)
			}
		}
		if tc.warn {
			ds, err := svc.BuildInsightDatasetForViewer(tc.user, true)
			if err != nil || ds.WorkspaceOAuthReady || len(ds.WorkspaceLinks) != 1 ||
				!strings.Contains(strings.Join(ds.Warnings, "\n"), "飞书个人授权未完成或已过期") {
				t.Errorf("%s: unexpected overview readiness or warnings: %v %+v", tc.user, err, ds.Warnings)
			}
		}
		if _, err := svc.ListInsightWorkspaceFiles(context.Background(), tc.user, "", "", ""); !errors.Is(err, tc.want) {
			t.Errorf("%s list: got %v, want %v", tc.user, err, tc.want)
		}
		if _, err := svc.ReadInsightWorkspaceFile(context.Background(), tc.user, "drive", "unknownFile01", ""); !errors.Is(err, tc.want) {
			t.Errorf("%s read: got %v, want %v", tc.user, err, tc.want)
		}
	}
}
