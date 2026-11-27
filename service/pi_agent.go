package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
)

// PiAgentRequest describes a unified Pi Agent invocation from workbench services or HTTP handlers.
type PiAgentRequest struct {
	SystemPrompt string
	Messages     []ChatMessage
	Tools        []piagent.ToolSpec
	Options      AIChatOptions
	MaxTurns     int
	OnEvent      func(piagent.StreamEvent)
}

func (s *WorkbenchService) getPiAgent() *piagent.Runner {
	if s.rootService != nil {
		return s.rootService.getPiAgent()
	}
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	return s.piAgent
}

// HasPiAgent reports whether the embedded Pi Agent runtime is initialized and active.
func (s *WorkbenchService) HasPiAgent() bool {
	return s.getPiAgent() != nil
}

// InitPiAgent initializes the shared Pi Agent sidecar runner (usable in prod and Pi integration tests).
func (s *WorkbenchService) InitPiAgent(workDir string) error {
	target := s
	if s.rootService != nil {
		target = s.rootService
	}
	target.proxyMu.Lock()
	defer target.proxyMu.Unlock()
	if target.piAgent != nil {
		return nil
	}
	runner, err := piagent.NewRunner(workDir)
	if err != nil {
		return err
	}
	configurePiProxy(runner, configuredProxy(target.accountStore))
	target.piAgent = runner
	return nil
}

// ShutdownPiAgent stops the Pi Agent sidecar runner cleanly on service shutdown.
func (s *WorkbenchService) ShutdownPiAgent() {
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	if s.piAgent != nil {
		s.piAgent.Shutdown()
		s.piAgent = nil
	}
}

func (s *WorkbenchService) resolveModelConfig(opts AIChatOptions) (*model.AIConfig, piagent.ModelConfig, error) {
	c := opts.Config
	if c == nil {
		c = s.accountStore.GetAIConfig()
	}
	if c == nil || strings.TrimSpace(c.BaseURL) == "" || strings.TrimSpace(c.Model) == "" {
		return nil, piagent.ModelConfig{}, ErrAINotConfigured
	}
	temp := aiTemp(c)
	if opts.Temperature != nil {
		temp = *opts.Temperature
	}
	maxTok := opts.MaxTokens
	if maxTok <= 0 {
		maxTok = 4096
	}
	mc := piagent.ModelConfig{
		BaseURL:        c.BaseURL,
		APIKey:         c.APIKey,
		Model:          c.Model,
		Temperature:    &temp,
		MaxTokens:      maxTok,
		NoThinking:     opts.NoThinking,
		TimeoutSeconds: max(aiTimeout(c), opts.TimeoutSeconds),
	}
	return c, mc, nil
}

// RunPiAgent executes a Pi Agent session with optional custom tools, image/file attachments, and conversation history.
func (s *WorkbenchService) RunPiAgent(ctx context.Context, req PiAgentRequest) (piagent.RunResult, error) {
	runner := s.getPiAgent()
	if runner == nil {
		return piagent.RunResult{}, fmt.Errorf("pi agent runtime is not initialized")
	}
	c, mc, err := s.resolveModelConfig(req.Options)
	if err != nil {
		return piagent.RunResult{}, err
	}

	systemPrompt := strings.TrimSpace(req.SystemPrompt)
	var history []piagent.HistoryMessage
	lastUserIdx := -1
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			lastUserIdx = i
			break
		}
	}

	var promptParts []string
	var images []piagent.ImageInput
	var extraParts []any

	appendParts := func(m ChatMessage) {
		if len(m.Parts) == 0 {
			if strings.TrimSpace(m.Content) != "" {
				promptParts = append(promptParts, m.Content)
			}
			return
		}
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				if strings.TrimSpace(p.Text) != "" {
					promptParts = append(promptParts, p.Text)
				}
			case "image_url":
				if p.ImageURL != nil {
					if mime, b64, ok := parseDataURL(p.ImageURL.URL); ok {
						images = append(images, piagent.ImageInput{MimeType: mime, Data: b64})
					}
				}
			case "file":
				if p.File != nil {
					if extracted, ok := extractPDFDataURLText(p.File.FileData); ok {
						promptParts = append(promptParts, fmt.Sprintf("附件 PDF %q 提取的文本内容：\n%s", p.File.Filename, extracted))
					} else {
						extraParts = append(extraParts, p)
					}
				}
			}
		}
	}

	for i, m := range req.Messages {
		if m.Role == "system" {
			if systemPrompt == "" {
				systemPrompt = m.Content
			} else if strings.TrimSpace(m.Content) != "" {
				systemPrompt += "\n\n" + m.Content
			}
			continue
		}
		if i == lastUserIdx {
			appendParts(m)
			continue
		}
		text := chatMessagePlainText(m)
		if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(text) != "" {
			history = append(history, piagent.HistoryMessage{Role: m.Role, Content: text})
		}
	}

	promptText := strings.Join(promptParts, "\n\n")
	if strings.TrimSpace(promptText) == "" && len(images) > 0 {
		promptText = "请识别附带图片中的信息。"
	}

	res, err := runner.Run(ctx, piagent.RunRequest{
		ModelConfig:  mc,
		SystemPrompt: systemPrompt,
		History:      history,
		Prompt:       promptText,
		Images:       images,
		ExtraParts:   extraParts,
		Tools:        req.Tools,
		MaxTurns:     req.MaxTurns,
		OnEvent:      req.OnEvent,
	})
	if err != nil && c.APIKey != "" && strings.Contains(err.Error(), c.APIKey) {
		log.Printf("⚠️ redacted secret from Pi Agent error")
		return piagent.RunResult{}, fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.APIKey, "***"))
	}
	return res, err
}

// OpenAIToolsToPiSpecs adapts standard OpenAI function tool definitions to Pi Agent custom tool specs.
func OpenAIToolsToPiSpecs(openAITools any, exec func(ctx context.Context, name string, rawArgs json.RawMessage) (string, error)) []piagent.ToolSpec {
	rawSlice, err := json.Marshal(openAITools)
	if err != nil {
		return nil
	}
	var defs []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Parameters  map[string]any `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(rawSlice, &defs); err != nil {
		return nil
	}
	out := make([]piagent.ToolSpec, 0, len(defs))
	for _, item := range defs {
		def := item
		if def.Function.Name == "" {
			continue
		}
		name := def.Function.Name
		params := def.Function.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, piagent.ToolSpec{
			Name:        name,
			Description: def.Function.Description,
			Parameters:  params,
			Handler: func(ctx context.Context, rawArgs json.RawMessage) (string, error) {
				return exec(ctx, name, rawArgs)
			},
		})
	}
	return out
}

func chatMessagePlainText(m ChatMessage) string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	var parts []string
	for _, p := range m.Parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func parseDataURL(raw string) (mime string, b64 string, ok bool) {
	if !strings.HasPrefix(raw, "data:") {
		return "", "", false
	}
	header, data, found := strings.Cut(strings.TrimPrefix(raw, "data:"), ";base64,")
	if !found || strings.TrimSpace(header) == "" || strings.TrimSpace(data) == "" {
		return "", "", false
	}
	return header, data, true
}

func extractPDFDataURLText(raw string) (string, bool) {
	mime, b64, ok := parseDataURL(raw)
	if !ok || !strings.EqualFold(mime, "application/pdf") {
		return "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(decoded) == 0 {
		return "", false
	}
	text, err := backgroundPDFText(decoded)
	if err != nil || strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}
