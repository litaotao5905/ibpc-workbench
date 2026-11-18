package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
)

func TestPiAgent_FormAssistToolsAndSelfCorrection(t *testing.T) {
	if !piagent.Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}

	svc, store := newMockService(t)
	if err := svc.InitPiAgent(t.TempDir()); err != nil {
		t.Fatalf("InitPiAgent: %v", err)
	}
	defer svc.ShutdownPiAgent()

	_, _ = store.UpsertWorkbenchUser("ou_dev_zhang", "张三", model.RoleMember)
	def, err := store.CreateListDef(model.ListDef{Name: "问题清单", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "版本号", Type: 1},
		{Name: "模块", Type: 3, Options: []string{"A12 离职管理", "A01 入职管理"}},
		{Name: "问题描述", Type: 1},
		{Name: "后端技术", Type: 11},
	}
	records := []model.ListRecord{
		{
			RecordID: "rec_sample_1",
			Fields: map[string]string{
				"版本号":  "V2.7.0",
				"模块":   "A12 离职管理",
				"问题描述": "离职申请页报错",
				"后端技术": "张三",
			},
		},
	}
	if err := store.SaveListData(def.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}

	var step atomic.Int32
	var seenTools strings.Builder
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			if m["role"] == "tool" {
				if c, ok := m["content"].(string); ok {
					seenTools.WriteString(c)
					seenTools.WriteByte('\n')
				}
			}
		}
		n := step.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []any{
							map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "search_sample_records", "arguments": `{"query":"离职"}`}},
							map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "search_people", "arguments": `{"query":"张三"}`}},
						},
					},
				}},
			})
		case 2:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []any{
							map[string]any{"id": "call_3", "type": "function", "function": map[string]any{"name": "validate_fields_draft", "arguments": `{"fields":{"版本号":"V2.7.0","模块":"离职","问题描述":"离职审批卡住","后端技术":"张三"}}`}},
						},
					},
				}},
			})
		case 3:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []any{
							map[string]any{"id": "call_4", "type": "function", "function": map[string]any{"name": "validate_fields_draft", "arguments": `{"fields":{"版本号":"V2.7.0","模块":"A12 离职管理","问题描述":"离职审批卡住","后端技术":"张三"}}`}},
						},
					},
				}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message": map[string]any{
						"role":    "assistant",
						"content": `{"fields":{"版本号":"V2.7.0","模块":"A12 离职管理","问题描述":"离职审批卡住","后端技术":"张三"},"reply":"已参考历史记录匹配模块与版本号，并绑定后端负责人张三。"}`,
					},
				}},
			})
		}
	}))
	defer remote.Close()

	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "sk-pi-test", Model: "test-model"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := svc.AssistListRecordRichWithAttachments(ctx, def.ID, "离职审批卡住，找张三看下", nil)
	if err != nil {
		t.Fatalf("AssistListRecordRichWithAttachments: %v", err)
	}
	if res.Fields["模块"] != "A12 离职管理" || res.Fields["版本号"] != "V2.7.0" || !strings.Contains(res.Fields["后端技术"], "ou_dev_zhang") {
		t.Fatalf("unexpected fields: %+v", res.Fields)
	}
	if !strings.Contains(res.Reply, "已参考历史记录") {
		t.Fatalf("expected agent reply, got %q", res.Reply)
	}
	toolLog := seenTools.String()
	if !strings.Contains(toolLog, `"V2.7.0"`) || !strings.Contains(toolLog, `"ou_dev_zhang"`) || !strings.Contains(toolLog, `"valid":false`) || !strings.Contains(toolLog, `"valid":true`) {
		t.Fatalf("missing expected tool loop trace: %s", toolLog)
	}
}

func TestPiAgent_SummaryAndDispatchPrompt(t *testing.T) {
	if !piagent.Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}

	svc, store := newMockService(t)
	if err := svc.InitPiAgent(t.TempDir()); err != nil {
		t.Fatalf("InitPiAgent: %v", err)
	}
	defer svc.ShutdownPiAgent()

	if err := store.AddConversation(&model.Conversation{ID: "pi-sum-1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMessage(&model.Message{ID: "m1", ConversationID: "pi-sum-1", SenderType: "user", Content: "登录报错已定位并在测试环境验证通过"}); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "登录报错原因已定位，目前已在测试环境修复并验证通过。"}}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": `{"title":"排查登录报错","prompt":"我这边发现测试环境登录接口偶发报错，麻烦协助排查日志并定位原因。"}`}}},
		})
	}))
	defer remote.Close()

	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "sk-pi-test", Model: "test-model"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sum, err := svc.GenerateConversationSummary(ctx, testAdmin, "pi-sum-1")
	if err != nil || !strings.Contains(sum, "测试环境修复并验证通过") {
		t.Fatalf("GenerateConversationSummary: %q %v", sum, err)
	}

	draft := svc.BuildDispatchPromptDraft(ctx, testAdmin, []model.SnapshotItem{{Title: "登录接口偶发报错"}}, "", "generate")
	if !draft.AIUsed || draft.Title != "排查登录报错" || !strings.Contains(draft.Prompt, "排查日志") {
		t.Fatalf("BuildDispatchPromptDraft unexpected: %+v", draft)
	}
}
