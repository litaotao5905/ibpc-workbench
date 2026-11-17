package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestWorkspaceCopy_IMAndDriveDocToWikiViaStageFolder(t *testing.T) {
	var failMove atomic.Bool
	var uploaded atomic.Int32
	var copiedDoc atomic.Int32
	var deletedStaged atomic.Int32

	const testChatID = "oc_abcdefghijklmnopqrstuvwxyz012345"
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/im/v1/chats/"+testChatID+"/members/is_in_chat":
			_, _ = w.Write([]byte(`{"code":0,"data":{"is_in_chat":true}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/im/v1/messages/om_msg1/resources/file_k1":
			_, _ = w.Write([]byte("hello-pdf-bytes"))
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/drive/explorer/v2/root_folder/meta":
			_, _ = w.Write([]byte(`{"code":0,"data":{"token":"fldROOT00001"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/drive/v1/files":
			_, _ = w.Write([]byte(`{"code":0,"data":{"has_more":false,"files":[{"name":"iBPC工作台暂存","token":"fldSTAGE0001","type":"folder"}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/drive/v1/files/upload_all":
			uploaded.Add(1)
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"code":0,"data":{"file_token":"boxcnUPLOAD01"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/drive/v1/files/docxORIG0001/copy":
			copiedDoc.Add(1)
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["folder_token"] != "fldSTAGE0001" {
				t.Errorf("copy folder_token=%q, want fldSTAGE0001", req["folder_token"])
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"file":{"token":"boxcnCOPY0001","url":"https://a.feishu.cn/docx/boxcnCOPY0001"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/wiki/v2/spaces/get_node":
			tok := r.URL.Query().Get("token")
			_, _ = w.Write([]byte(`{"code":0,"data":{"node":{"space_id":"777","node_token":"` + tok + `","title":"周报文档"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/wiki/v2/spaces/777/nodes/move_docs_to_wiki":
			if failMove.Load() {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":99991679,"msg":"Unauthorized. required [wiki:wiki]"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"wiki_token":"wikNEW000001"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/open-apis/drive/v1/files/boxcnUPLOAD01":
			deletedStaged.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":"del"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{DataDir: dir},
		Feishu: config.FeishuConfig{BaseURL: remote.URL, AppID: "cli_test", AppSecret: "sec_test", GroupChatID: testChatID},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{
		OpenID:      model.SeedAdminOpenID,
		AccessToken: "u-tok",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddConversation(&model.Conversation{
		ID:     "conv_1",
		ChatID: testChatID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergeConversationMessages("conv_1", []*model.Message{
		{
			ID:          "om_msg1",
			FeishuMsgID: "om_msg1",
			SenderType:  "user",
			MsgType:     "file",
			CreatedAt:   time.Now(),
			Content:     "[📎 需求.pdf](feishu-res://file/om_msg1/file_k1?name=%E9%9C%80%E6%B1%82.pdf)",
		},
	}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(cfg, service.NewWorkbenchService(cfg, store))
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// 1. IM attachment -> stage folder -> move to wiki
	w := do(mux, http.MethodPost, "/api/workspace/copy", `{
		"kind":"im","conv_id":"conv_1","msg_id":"om_msg1","key":"file_k1","res_type":"file","name":"需求.pdf",
		"dest_source":"wiki","dest_space_id":"777","dest_parent_token":"wikPARENT001"
	}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "wikNEW000001") || uploaded.Load() != 1 {
		t.Fatalf("IM to wiki failed: %d %s (uploaded=%d)", w.Code, w.Body.String(), uploaded.Load())
	}

	// 2. Drive docx link -> copy to stage folder -> move to wiki
	wLink := do(mux, http.MethodPost, "/api/workspace/copy", `{
		"kind":"link","url":"https://a.feishu.cn/docx/docxORIG0001","name":"方案文档",
		"dest_source":"wiki","dest_space_id":"777","dest_parent_token":"wikPARENT001"
	}`, nil)
	if wLink.Code != http.StatusOK || !strings.Contains(wLink.Body.String(), "wikNEW000001") || copiedDoc.Load() != 1 {
		t.Fatalf("Doc link to wiki failed: %d %s (copied=%d)", wLink.Code, wLink.Body.String(), copiedDoc.Load())
	}

	// 3. When move fails due to missing wiki scope, staged file is cleaned up and need_scope=true returned
	failMove.Store(true)
	wFail := do(mux, http.MethodPost, "/api/workspace/copy", `{
		"kind":"im","conv_id":"conv_1","msg_id":"om_msg1","key":"file_k1","res_type":"file","name":"需求.pdf",
		"dest_source":"wiki","dest_space_id":"777","dest_parent_token":"wikPARENT001"
	}`, nil)
	if wFail.Code != http.StatusOK || !strings.Contains(wFail.Body.String(), `"need_scope":true`) || deletedStaged.Load() != 1 {
		t.Fatalf("expected need_scope + staged cleanup, got %d %s (deleted=%d)", wFail.Code, wFail.Body.String(), deletedStaged.Load())
	}

	// 4. ?workspace=true OAuth URL requests drive:drive & wiki:wiki
	wAuth := do(mux, http.MethodGet, "/api/feishu/oauth/url?workspace=true&origin=http://127.0.0.1:8099", "", nil)
	if wAuth.Code != http.StatusOK || !strings.Contains(wAuth.Body.String(), "drive%3Adrive") || !strings.Contains(wAuth.Body.String(), "wiki%3Awiki") {
		t.Fatalf("expected workspace scopes in oauth url, got %d %s", wAuth.Code, wAuth.Body.String())
	}
}
