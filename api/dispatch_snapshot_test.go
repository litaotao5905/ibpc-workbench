package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestAPI_DispatchPromptDraftAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server: config.ServerConfig{Addr: "127.0.0.1:0", DataDir: dir, Mock: true},
		Feishu: config.FeishuConfig{AppID: "cli_mock", GroupChatID: "oc_mock", MyUserName: "李涛涛"},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	def, err := svc.CreateList(service.Actor{OpenID: "ou_admin", Name: "李涛涛"}, service.ListDefInput{
		Name: "问题清单", URL: "https://x.feishu.cn/base/basQQQQQQQQQQQQQQ?table=tblQgr1L0PEBDs5o",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitListSync(def.ID, 5*time.Second)
	if err := store.SaveListData(def.ID,
		[]model.ListField{{Name: "标题", Type: 1, Primary: true}, {Name: "问题描述", Type: 1}},
		[]model.ListRecord{{RecordID: "rec_1", Fields: map[string]string{"标题": "接口超时", "问题描述": "列表查询 30s 超时"}}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(cfg, svc)
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	wDraft := postJSON(mux, "/api/dispatch-prompt-draft", map[string]any{
		"source_items": []model.SourceItem{{ListID: def.ID, RecordID: "rec_1"}},
		"mode":         "generate",
	})
	if wDraft.Code != http.StatusOK {
		t.Fatalf("draft status = %d body=%s", wDraft.Code, wDraft.Body.String())
	}
	var draftResp struct {
		Code int `json:"code"`
		Data struct {
			Prompt    string `json:"prompt"`
			ItemCount int    `json:"item_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wDraft.Body.Bytes(), &draftResp); err != nil || draftResp.Code != 0 {
		t.Fatalf("decode draftResp failed: %v body=%s", err, wDraft.Body.String())
	}
	if draftResp.Data.ItemCount != 1 || draftResp.Data.Prompt == "" {
		t.Fatalf("unexpected draft data: %+v", draftResp.Data)
	}

	wDisp := postJSON(mux, "/api/tasks-dispatch", model.DispatchTaskReq{
		SourceItems:       []model.SourceItem{{ListID: def.ID, RecordID: "rec_1"}},
		ConversationTitle: "接口超时排查",
		InitialPrompt:     draftResp.Data.Prompt,
	})
	if wDisp.Code != http.StatusOK {
		t.Fatalf("dispatch status = %d body=%s", wDisp.Code, wDisp.Body.String())
	}
	var dispResp struct {
		Data struct {
			Conversation model.Conversation `json:"conversation"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wDisp.Body.Bytes(), &dispResp)

	reqSnap := httptest.NewRequest(http.MethodGet, "/api/conversations/"+dispResp.Data.Conversation.ID+"/snapshot", nil)
	wSnap := httptest.NewRecorder()
	mux.ServeHTTP(wSnap, reqSnap)
	if wSnap.Code != http.StatusOK {
		t.Fatalf("snapshot status = %d body=%s", wSnap.Code, wSnap.Body.String())
	}
	var snapResp struct {
		Code int                         `json:"code"`
		Data *model.ConversationSnapshot `json:"data"`
	}
	if err := json.Unmarshal(wSnap.Body.Bytes(), &snapResp); err != nil || snapResp.Data == nil {
		t.Fatalf("decode snapResp failed: %v body=%s", err, wSnap.Body.String())
	}
	if len(snapResp.Data.Items) != 1 || snapResp.Data.Items[0].Fields["问题描述"] != "列表查询 30s 超时" {
		t.Fatalf("unexpected snapshot items: %+v", snapResp.Data.Items)
	}
}
