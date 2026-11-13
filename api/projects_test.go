package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestProjectAPI(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.NewStore(tmpDir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	cfg := &config.AppConfig{}
	cfg.Server.DataDir = tmpDir
	svc := service.NewWorkbenchService(cfg, store)
	handler := NewHandler(cfg, svc)

	// 1. GET /api/projects 默认包含 default 项目
	req := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	rr := httptest.NewRecorder()
	handler.handleProjects(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/projects expected 200, got %d", rr.Code)
	}
	var res struct {
		Code int             `json:"code"`
		Data []model.Project `json:"data"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(res.Data) == 0 || res.Data[0].ID != "default" {
		t.Fatalf("expected default project, got %+v", res.Data)
	}

	// 2. 添加全局 link
	linkBody, _ := json.Marshal(map[string]interface{}{
		"project_id": "default",
		"link": model.WorkspaceLink{
			Source: "drive",
			Token:  "folder_token_123",
			Name:   "默认项目资料库",
			Kind:   "folder",
		},
	})
	reqAdd := httptest.NewRequest(http.MethodPost, "/api/projects/global-links", bytes.NewReader(linkBody))
	user := &model.WorkbenchUser{OpenID: "ou_test_admin"}
	reqAdd = reqAdd.WithContext(withUser(reqAdd.Context(), user))
	rrAdd := httptest.NewRecorder()
	handler.handleProjectGlobalLinkAdd(rrAdd, reqAdd)
	if rrAdd.Code != http.StatusOK {
		t.Fatalf("add global link expected 200, got %d", rrAdd.Code)
	}

	// 3. 验证通过 handleWorkspaceLinks 带 project_id 可以合并取回
	reqWS := httptest.NewRequest(http.MethodGet, "/api/workspace/links?scope=global&project_id=default", nil)
	reqWS = reqWS.WithContext(withUser(reqWS.Context(), user))
	rrWS := httptest.NewRecorder()
	handler.handleWorkspaceLinks(rrWS, reqWS)
	if rrWS.Code != http.StatusOK {
		t.Fatalf("GET workspace links expected 200, got %d", rrWS.Code)
	}
	var resWS struct {
		Code int                  `json:"code"`
		Data []model.WorkspaceLink `json:"data"`
	}
	_ = json.NewDecoder(rrWS.Body).Decode(&resWS)
	if len(resWS.Data) != 1 || resWS.Data[0].Token != "folder_token_123" {
		t.Fatalf("expected merged global link, got %+v", resWS.Data)
	}
}
