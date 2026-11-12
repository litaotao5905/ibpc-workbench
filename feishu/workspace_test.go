package feishu

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWorkspaceBrowseAndCopy(t *testing.T) {
	var tenantCalls int32
	var copyBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/drive/v1/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("folder_token") != "fldAAAAAAAA1" {
			t.Errorf("folder_token = %q", r.URL.Query().Get("folder_token"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "next_page_token": "p2", "files": []any{
			map[string]any{"name": "子文件夹", "token": "fldBBBBBBBB2", "type": "folder", "url": "https://x.feishu.cn/drive/folder/fldBBBBBBBB2"},
			map[string]any{"name": "说明.docx", "token": "docxCCCCCCC3", "type": "docx", "url": "https://x.feishu.cn/docx/docxCCCCCCC3"},
		}}})
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"name": "项目库", "space_id": "777"}}}})
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces/777/nodes", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("parent_node_token") != "wikNODE0001" {
			t.Errorf("parent = %q", r.URL.Query().Get("parent_node_token"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"node_token": "wikNODE0002", "obj_token": "docxDDDDDDD4", "obj_type": "docx", "title": "计划", "has_child": true}}}})
	})
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"metas": []any{map[string]any{"doc_token": "docxDDDDDDD4", "doc_type": "docx", "url": "https://x.feishu.cn/docx/docxDDDDDDD4"}}}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/docxCCCCCCC3/copy", func(w http.ResponseWriter, r *http.Request) {
		copyBody = readBody(t, r)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"file": map[string]any{"token": "newTok0000001", "url": "https://x.feishu.cn/docx/newTok0000001"}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	nodes, next, err := s.BrowseDrive("fldAAAAAAAA1", "")
	if err != nil || next != "p2" || len(nodes) != 2 || !nodes[0].Expandable || nodes[0].Kind != "folder" || nodes[1].Expandable || nodes[1].Kind != "file" {
		t.Fatalf("drive: %+v next=%q err=%v", nodes, next, err)
	}
	sp, _, err := s.BrowseWikiSpaces("")
	if err != nil || len(sp) != 1 || sp[0].Kind != "space" || sp[0].SpaceID != "777" || !sp[0].Expandable {
		t.Fatalf("spaces: %+v %v", sp, err)
	}
	wn, _, err := s.BrowseWikiNodes("777", "wikNODE0001", "")
	if err != nil || len(wn) != 1 || wn[0].Token != "wikNODE0002" || !wn[0].Expandable || wn[0].URL == "" {
		t.Fatalf("wiki nodes: %+v %v", wn, err)
	}
	tok, u, err := s.CopyDriveFile("docxCCCCCCC3", "docx", "fldTARGET001", "说明.docx")
	if err != nil || tok != "newTok0000001" || u == "" {
		t.Fatalf("copy: %q %q %v", tok, u, err)
	}
	if copyBody["folder_token"] != "fldTARGET001" || copyBody["type"] != "docx" || copyBody["name"] != "说明.docx" {
		t.Errorf("copy body = %v", copyBody)
	}
	_ = atomic.LoadInt32(&tenantCalls)
}
