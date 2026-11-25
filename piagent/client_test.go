package piagent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadRunStream(t *testing.T) {
	longText := strings.Repeat("项目", 12000)
	wire := strings.Join([]string{
		"",
		`{"type":"thinking_delta","delta":"正在核查"}`,
		`{"type":"tool_start","name":"lookup_owner","args":{"module":"A12"}}`,
		`{"type":"tool_end","name":"lookup_owner","is_error":true}`,
		`{"type":"text_delta","delta":"## 进展"}`,
		fmt.Sprintf(`{"type":"result","ok":true,"text":%q,"thinking":"核查完毕","finish_reason":"stop","tool_calls_count":1}`, longText),
	}, "\n")
	var events []StreamEvent
	result, err := readRunStream(strings.NewReader(wire), func(ev StreamEvent) { events = append(events, ev) }, "")
	if err != nil || result.Text != longText || result.Thinking != "核查完毕" || result.FinishReason != "stop" || result.ToolCallsCount != 1 {
		t.Fatalf("stream result: text length %d, thinking=%q, finish=%q, calls=%d, err=%v",
			len(result.Text), result.Thinking, result.FinishReason, result.ToolCallsCount, err)
	}
	if len(events) != 4 || events[0].Type != "thinking_delta" || events[0].Delta != "正在核查" ||
		events[1].Type != "tool_start" || events[1].Name != "lookup_owner" || string(events[1].Args) != `{"module":"A12"}` ||
		events[2].Type != "tool_end" || !events[2].IsError || events[3].Delta != "## 进展" {
		t.Fatalf("unexpected deltas: %+v", events)
	}
}

func TestReadRunStreamRequiresResultAndRedactsErrors(t *testing.T) {
	noop := func(StreamEvent) {}
	_, err := readRunStream(strings.NewReader(`{"type":"text_delta","delta":"partial"}`), noop, "")
	if err == nil || !strings.Contains(err.Error(), "before the final result") {
		t.Fatalf("unexpected missing result error: %v", err)
	}
	_, err = readRunStream(strings.NewReader(`{"type":"result","ok":false,"error":"provider rejected sk-unit-secret"}`), noop, "sk-unit-secret")
	if err == nil || err.Error() != "provider rejected ***" {
		t.Fatalf("unexpected provider error: %v", err)
	}
}

func TestRunner_ReasoningAndLength(t *testing.T) {
	if !Available() {
		t.Skip("node or @earendil-works/pi-coding-agent not available")
	}
	runner, err := NewRunner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Shutdown()

	for _, tc := range []struct {
		name        string
		model       string
		upstreamSSE bool
		noThinking  bool
	}{
		{name: "deepseek SSE", model: "deepseek-flash", upstreamSSE: true},
		{name: "generic SSE", model: "custom-model", upstreamSSE: true},
		{name: "deepseek JSON", model: "deepseek-flash"},
		{name: "deepseek direct", model: "deepseek-flash", noThinking: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const reasoning = "正在规划页面"
			receivedDelta := make(chan struct{}, 1)
			mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					MaxTokens int               `json:"max_tokens"`
					Thinking  map[string]string `json:"thinking"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("invalid upstream request: %v", err)
				}
				if req.MaxTokens != 131072 {
					t.Errorf("max_tokens = %d, want 131072", req.MaxTokens)
				}
				if tc.noThinking {
					if req.Thinking["type"] != "disabled" {
						t.Errorf("thinking = %v, want disabled", req.Thinking)
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"<html></html>"}}]}`)
					return
				}
				if req.Thinking["type"] == "disabled" {
					t.Errorf("reasoning unexpectedly disabled: %v", req.Thinking)
				}
				if !tc.upstreamSSE {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"","reasoning_content":%q}}]}`, reasoning)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":%q},\"finish_reason\":null}]}\n\n", reasoning)
				w.(http.Flusher).Flush()
				select {
				case <-receivedDelta:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer mockLLM.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			request := RunRequest{
				ModelConfig: ModelConfig{
					BaseURL: mockLLM.URL + "/v1", APIKey: "sk-test", Model: tc.model,
					MaxTokens: 131072, NoThinking: tc.noThinking,
				},
				Prompt: "生成项目看板",
			}
			var events []StreamEvent
			if !tc.noThinking {
				request.OnEvent = func(ev StreamEvent) {
					events = append(events, ev)
					if len(events) == 1 && ev.Type == "thinking_delta" && ev.Delta == reasoning {
						receivedDelta <- struct{}{}
					}
				}
			}
			res, err := runner.Run(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if tc.noThinking {
				if res.FinishReason != "stop" || res.Text != "<html></html>" {
					t.Fatalf("unexpected direct result: %+v", res)
				}
				return
			}
			if res.FinishReason != "length" || res.Thinking != reasoning || res.Text != "" {
				t.Fatalf("unexpected truncated result: %+v", res)
			}
			if len(events) != 1 || events[0].Type != "thinking_delta" || events[0].Delta != reasoning {
				t.Fatalf("unexpected reasoning events: %+v", events)
			}
		})
	}
}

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
