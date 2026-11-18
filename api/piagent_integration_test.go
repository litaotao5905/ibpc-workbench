package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/piagent"
)

func TestPiAgent_ConfigCenterAndInsightsEndToEnd(t *testing.T) {
	if !piagent.Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}

	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	if err := h.svc.InitPiAgent(t.TempDir()); err != nil {
		t.Fatalf("InitPiAgent: %v", err)
	}
	defer h.svc.ShutdownPiAgent()

	admin := mockAdminCookie(t, mux)
	f := &fakeLLM{replies: []string{
		toolCallReply("cc_1", "list_configurable_items", map[string]any{}),
		textReply("配置中心已就绪，可通过 AI 能力或飞书配置继续调整。"),
		toolCallReply("ins_1", "get_project_overview", map[string]any{}),
		textReply(`{"title":"项目概况","summary":"当前项目清单正常。","cards":[{"kind":"metric","title":"清单数","value":"0","text":"已检查缓存清单"}],"follow_ups":["同步清单"]}`),
	}}
	aiSrv := httptest.NewServer(f.handler())
	defer aiSrv.Close()

	wCfg := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"`+aiSrv.URL+`/v1","api_key":"sk-pi-api-test","model":"test-model"}`, admin)
	if wCfg.Code != http.StatusOK {
		t.Fatalf("save ai config failed: %d %s", wCfg.Code, wCfg.Body.String())
	}

	// 1. Config Center chat via Pi Agent
	wCC := do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"当前有哪些可配置项"}]}`, admin)
	if wCC.Code != http.StatusOK || !strings.Contains(wCC.Body.String(), "配置中心已就绪") {
		t.Fatalf("config-center chat via Pi failed: %d %s", wCC.Code, wCC.Body.String())
	}

	// 2. AI Insights chat via Pi Agent
	wIns := do(mux, http.MethodPost, "/api/insights/chat", `{"text":"看下项目整体概览"}`, admin)
	if wIns.Code != http.StatusOK || !strings.Contains(wIns.Body.String(), "项目概况") {
		t.Fatalf("insights chat via Pi failed: %d %s", wIns.Code, wIns.Body.String())
	}
}
