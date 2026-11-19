package piagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunner_ToolLoopAndCallbackAuth(t *testing.T) {
	if !Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}

	var llmCalls atomic.Int32
	var sawHistoryUser, sawHistoryAssistant atomic.Bool
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Messages []json.RawMessage `json:"messages"`
			Tools    []any             `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for _, rawMsg := range req.Messages {
			s := string(rawMsg)
			if strings.Contains(s, "离职模块有问题") {
				sawHistoryUser.Store(true)
			}
			if strings.Contains(s, "A12 离职管理") {
				sawHistoryAssistant.Store(true)
			}
		}
		callNum := llmCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if callNum == 1 {
			if len(req.Tools) != 1 {
				t.Errorf("expected 1 custom tool, got %d", len(req.Tools))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []any{map[string]any{
							"id":   "call_lookup_1",
							"type": "function",
							"function": map[string]any{
								"name":      "lookup_owner",
								"arguments": `{"module":"A12 离职管理"}`,
							},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"模块":"A12 离职管理","后端技术":"张三"}`,
				},
			}},
		})
	}))
	defer mockLLM.Close()

	runner, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var toolCalled atomic.Bool
	res, err := runner.Run(ctx, RunRequest{
		ModelConfig: ModelConfig{
			BaseURL: mockLLM.URL + "/v1",
			APIKey:  "sk-secret-key-xyz",
			Model:   "test-model",
		},
		SystemPrompt: "你是表单填写 Agent。",
		History: []HistoryMessage{
			{Role: "user", Content: "离职模块有问题"},
			{Role: "assistant", Content: `{"模块":"A12 离职管理"}`},
		},
		Prompt: "帮我看下后端负责是谁",
		Images: []ImageInput{
			{MimeType: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="},
		},
		Tools: []ToolSpec{
			{
				Name:        "lookup_owner",
				Description: "查询模块负责人",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"module": map[string]any{"type": "string"},
					},
					"required": []string{"module"},
				},
				Handler: func(ctx context.Context, rawArgs json.RawMessage) (string, error) {
					toolCalled.Store(true)
					var a struct {
						Module string `json:"module"`
					}
					_ = json.Unmarshal(rawArgs, &a)
					if a.Module != "A12 离职管理" {
						t.Errorf("unexpected tool arg: %s", string(rawArgs))
					}
					return `{"owner":"张三"}`, nil
				},
			},
		},
		MaxTurns: 5,
	})
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}
	if !toolCalled.Load() || res.ToolCallsCount != 1 {
		t.Fatalf("expected tool to run once, called=%v count=%d", toolCalled.Load(), res.ToolCallsCount)
	}
	if !sawHistoryUser.Load() || !sawHistoryAssistant.Load() {
		t.Fatalf("expected seeded history messages to reach LLM request: user=%v assistant=%v", sawHistoryUser.Load(), sawHistoryAssistant.Load())
	}
	if !strings.Contains(res.Text, `"后端技术":"张三"`) {
		t.Fatalf("unexpected final text: %s", res.Text)
	}
}

func TestRunner_RelativeWorkDir(t *testing.T) {
	if !Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	runner, err := NewRunner("data")
	if err != nil {
		t.Fatalf("NewRunner relative: %v", err)
	}
	defer runner.Shutdown()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer mockLLM.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := runner.Run(ctx, RunRequest{
		ModelConfig: ModelConfig{BaseURL: mockLLM.URL + "/v1", APIKey: "sk-test", Model: "test"},
		Prompt:      "ping",
	})
	if err != nil || strings.TrimSpace(res.Text) != "ok" {
		t.Fatalf("relative workDir run failed: res=%+v err=%v", res, err)
	}
}
