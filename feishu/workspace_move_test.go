package feishu

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceMoveToWiki_StageAndAsyncTask(t *testing.T) {
	oldInterval := wikiMovePollInterval
	wikiMovePollInterval = time.Millisecond
	t.Cleanup(func() { wikiMovePollInterval = oldInterval })

	var taskPolls atomic.Int32
	var createFolderCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/drive/explorer/v2/root_folder/meta", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"token": "fldROOT00001"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("folder_token") != "fldROOT00001" {
			t.Errorf("unexpected folder_token=%q", r.URL.Query().Get("folder_token"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "files": []any{}}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/create_folder", func(w http.ResponseWriter, r *http.Request) {
		createFolderCalls.Add(1)
		body := readBody(t, r)
		if body["name"] != workspaceStageFolderName || body["folder_token"] != "fldROOT00001" {
			t.Errorf("unexpected create_folder body: %+v", body)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"token": "fldSTAGE0001"}})
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces/get_node", func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("token")
		switch tok {
		case "wikPARENT0001":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"node": map[string]any{"space_id": "777", "node_token": tok, "title": "启动会"}}})
		case "wikMOVEDASYNC":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"node": map[string]any{"space_id": "777", "node_token": tok, "title": "会议纪要.pdf"}}})
		default:
			writeJSON(w, 404, map[string]any{"code": 404, "msg": "not found"})
		}
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces/777/nodes/move_docs_to_wiki", func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		switch body["obj_token"] {
		case "boxcnSYNC0001":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"wiki_token": "wikMOVEDSYNC"}})
		case "boxcnASYNC001":
			if body["obj_type"] != "file" || body["parent_wiki_token"] != "wikPARENT0001" {
				t.Errorf("unexpected move body: %+v", body)
			}
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"task_id": "tskMOVE0001"}})
		case "boxcnDENIED01":
			writeJSON(w, 403, map[string]any{"code": 99991679, "msg": "Unauthorized. required [wiki:wiki]"})
		default:
			writeJSON(w, 400, map[string]any{"code": 400, "msg": "bad obj_token"})
		}
	})
	mux.HandleFunc("/open-apis/wiki/v2/tasks/tskMOVE0001", func(w http.ResponseWriter, r *http.Request) {
		switch taskPolls.Add(1) {
		case 1:
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"task": map[string]any{"task_id": "tskMOVE0001", "move_result": []any{}}}})
		case 2:
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"task": map[string]any{"task_id": "tskMOVE0001", "move_result": []any{
				map[string]any{"status": 1, "status_msg": "processing"},
			}}}})
		default:
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"task": map[string]any{"task_id": "tskMOVE0001", "move_result": []any{
				map[string]any{"status": 0, "status_msg": "success", "node": map[string]any{"node_token": "wikMOVEDASYNC", "title": "会议纪要.pdf"}},
			}}}})
		}
	})
	mux.HandleFunc("/open-apis/wiki/v2/spaces/777/nodes", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"node_token": "wikNOURL0001", "obj_token": "docxNOURL001", "obj_type": "docx", "title": "无Meta链接节点"}}}})
	})
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"metas": []any{}}})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	stage, err := s.EnsureWorkspaceStageFolder()
	if err != nil || stage != "fldSTAGE0001" || createFolderCalls.Load() != 1 {
		t.Fatalf("EnsureWorkspaceStageFolder = %q err=%v", stage, err)
	}

	// Wiki nodes fallback URL when batch_query omits url
	wn, _, err := s.BrowseWikiNodes("777", "", "")
	if err != nil || len(wn) != 1 || wn[0].URL != "https://www.feishu.cn/wiki/wikNOURL0001" {
		t.Fatalf("BrowseWikiNodes fallback URL = %+v err=%v", wn, err)
	}

	// Sync move
	tok, _, u, err := s.MoveDocToWiki("777", "wikPARENT0001", "docx", "boxcnSYNC0001")
	if err != nil || tok != "wikMOVEDSYNC" || u != "https://www.feishu.cn/wiki/wikMOVEDSYNC" {
		t.Fatalf("sync move failed: tok=%q u=%q err=%v", tok, u, err)
	}

	// Async task polling move (empty -> status:1 processing -> status:0 success)
	tok, title, u, err := s.MoveDocToWiki("777", "wikPARENT0001", "file", "boxcnASYNC001")
	if err != nil || tok != "wikMOVEDASYNC" || title != "会议纪要.pdf" || u != "https://www.feishu.cn/wiki/wikMOVEDASYNC" || taskPolls.Load() != 3 {
		t.Fatalf("async move failed: tok=%q title=%q u=%q polls=%d err=%v", tok, title, u, taskPolls.Load(), err)
	}

	// Unsupported obj_type rejected
	if _, _, _, err := s.MoveDocToWiki("777", "", "folder", "fldROOT00001"); err == nil || !strings.Contains(err.Error(), "暂不支持") {
		t.Fatalf("expected folder error, got %v", err)
	}

	// Permission failure surfaced as ErrDrivePermission
	if _, _, _, err := s.MoveDocToWiki("777", "wikPARENT0001", "file", "boxcnDENIED01"); !errors.Is(err, ErrDrivePermission) {
		t.Fatalf("expected ErrDrivePermission, got %v", err)
	}
}
