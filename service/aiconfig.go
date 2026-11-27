package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ibpc-workbench/internal/netproxy"
	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
)

// ErrAINotConfigured AI 能力尚未配置
var ErrAINotConfigured = errors.New("AI 能力未配置")

const (
	aiDefaultTemperature = 0.2
	aiDefaultTimeout     = 60
)

// ChatMessage OpenAI 兼容的对话消息
type ChatMessage struct {
	Role    string            `json:"role"`
	Content string            `json:"content"`
	Parts   []chatContentPart `json:"-"`
}

type chatContentPart struct {
	Type     string         `json:"type"`
	Text     string         `json:"text,omitempty"`
	ImageURL *chatImageURL  `json:"image_url,omitempty"`
	File     *chatInputFile `json:"file,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"`
}

type chatInputFile struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"`
}

func (m ChatMessage) MarshalJSON() ([]byte, error) {
	var content any = m.Content
	if len(m.Parts) > 0 {
		content = m.Parts
	}
	return json.Marshal(struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}{m.Role, content})
}

// AIChatOptions 单次调用参数（零值=沿用配置）
type AIChatOptions struct {
	Temperature    *float64
	MaxTokens      int
	TimeoutSeconds int
	NoThinking     bool // Disable provider reasoning on models that support it.
	// Config 临时配置（测试连接用未保存的值）；nil 用已保存配置
	Config *model.AIConfig
}

// AIConfigView 对外展示的配置（不含明文 key）
type AIConfigView struct {
	BaseURL        string    `json:"base_url"`
	Model          string    `json:"model"`
	Temperature    float64   `json:"temperature"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	HasKey         bool      `json:"has_key"`
	KeyHint        string    `json:"key_hint"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
	UpdatedBy      string    `json:"updated_by,omitempty"`
}

// AIConfigInput 保存/测试入参。APIKey：空串=保持原值，"-"=清除
type AIConfigInput struct {
	BaseURL        string   `json:"base_url"`
	APIKey         string   `json:"api_key"`
	Model          string   `json:"model"`
	Temperature    *float64 `json:"temperature"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

// AITestResult 测试连接结果
type AITestResult struct {
	OK         bool   `json:"ok"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	Reply      string `json:"reply,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Error      string `json:"error,omitempty"`
}

func keyHint(k string) string {
	if k == "" {
		return ""
	}
	r := []rune(k)
	if len(r) <= 4 {
		return "****"
	}
	return "****" + string(r[len(r)-4:])
}

func aiTemp(c *model.AIConfig) float64 {
	if c != nil && c.Temperature != nil {
		return *c.Temperature
	}
	return aiDefaultTemperature
}

func aiTimeout(c *model.AIConfig) int {
	if c != nil && c.TimeoutSeconds > 0 {
		return c.TimeoutSeconds
	}
	return aiDefaultTimeout
}

// GetAIConfigView 返回脱敏后的配置
func (s *WorkbenchService) GetAIConfigView() AIConfigView {
	c := s.accountStore.GetAIConfig()
	v := AIConfigView{Temperature: aiTemp(c), TimeoutSeconds: aiTimeout(c)}
	if c != nil {
		v.BaseURL, v.Model, v.UpdatedAt, v.UpdatedBy = c.BaseURL, c.Model, c.UpdatedAt, c.UpdatedBy
		v.HasKey, v.KeyHint = c.APIKey != "", keyHint(c.APIKey)
	}
	return v
}

func normalizeBaseURL(raw string) (string, error) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "", nil
	}
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return "", errors.New("接口地址须以 http:// 或 https:// 开头")
	}
	return u, nil
}

// aiOrigin compares HTTP origins including their effective port.
func aiOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	// DNS labels are ASCII case-insensitive. Keep non-ASCII input distinct.
	host := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, u.Hostname())
	return u.Scheme + "://" + net.JoinHostPort(host, port)
}

// mergeAIInput 把入参合并到已存配置上（不落盘）
func (s *WorkbenchService) mergeAIInput(in AIConfigInput) (model.AIConfig, error) {
	var c model.AIConfig
	if cur := s.accountStore.GetAIConfig(); cur != nil {
		c = *cur
	}
	base, err := normalizeBaseURL(in.BaseURL)
	if err != nil {
		return c, err
	}
	previousBase := c.BaseURL
	c.BaseURL = base
	c.Model = strings.TrimSpace(in.Model)
	switch k := strings.TrimSpace(in.APIKey); k {
	case "", keyHint(c.APIKey), "****":
		if aiOrigin(previousBase) != aiOrigin(base) {
			c.APIKey = ""
		}
	case "-":
		c.APIKey = ""
	default:
		c.APIKey = k
	}
	if in.Temperature != nil {
		if *in.Temperature < 0 || *in.Temperature > 2 {
			return c, errors.New("温度须在 0~2 之间")
		}
		t := *in.Temperature
		c.Temperature = &t
	} else {
		c.Temperature = nil
	}
	if in.TimeoutSeconds < 0 || in.TimeoutSeconds > 600 {
		return c, errors.New("超时秒数须在 1~600 之间")
	}
	c.TimeoutSeconds = in.TimeoutSeconds
	return c, nil
}

// SaveAIConfig 保存配置（管理员）
func (s *WorkbenchService) SaveAIConfig(actor Actor, in AIConfigInput) (AIConfigView, error) {
	c, err := s.mergeAIInput(in)
	if err != nil {
		return AIConfigView{}, err
	}
	c.UpdatedBy = actor.Name
	if c.UpdatedBy == "" {
		c.UpdatedBy = actor.OpenID
	}
	if _, err := s.accountStore.SaveAIConfig(c); err != nil {
		return AIConfigView{}, err
	}
	return s.GetAIConfigView(), nil
}

// TestAIConfig 测试连接；in 为 nil 时用已保存配置
func (s *WorkbenchService) TestAIConfig(ctx context.Context, in *AIConfigInput) AITestResult {
	var cfg *model.AIConfig
	if in != nil {
		c, err := s.mergeAIInput(*in)
		if err != nil {
			return AITestResult{Error: err.Error()}
		}
		cfg = &c
	}
	start := time.Now()
	reply, status, err := s.aiChat(ctx, []ChatMessage{{Role: "user", Content: "请只回复：ok"}}, AIChatOptions{MaxTokens: 16, Config: cfg})
	res := AITestResult{ElapsedMS: time.Since(start).Milliseconds(), HTTPStatus: status}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	r := []rune(reply)
	if len(r) > 200 {
		r = r[:200]
	}
	res.OK, res.Reply = true, string(r)
	return res
}

// AIChat 通用对话调用：启用 Pi Agent 时统一经由 Pi Agent 运行，未启用时回退基础 OpenAI 兼容接口
func (s *WorkbenchService) AIChat(ctx context.Context, messages []ChatMessage, opts AIChatOptions) (string, error) {
	msg, err := s.AIChatWithResult(ctx, messages, opts, nil)
	return msg.Content, err
}

// AIChatWithResult retains the completion reason and streams events when Pi Agent is enabled.
func (s *WorkbenchService) AIChatWithResult(ctx context.Context, messages []ChatMessage, opts AIChatOptions, onEvent func(piagent.StreamEvent)) (AIAssistantMessage, error) {
	if s.HasPiAgent() {
		res, err := s.RunPiAgent(ctx, PiAgentRequest{
			Messages: messages,
			Options:  opts,
			OnEvent:  onEvent,
		})
		if err != nil {
			return AIAssistantMessage{}, err
		}
		return AIAssistantMessage{Content: res.Text, FinishReason: res.FinishReason}, nil
	}
	msg, _, err := s.aiCompletion(ctx, messages, nil, opts)
	return msg, err
}

func chatEndpoint(base string) string {
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

func (s *WorkbenchService) aiChat(ctx context.Context, messages []ChatMessage, opts AIChatOptions) (string, int, error) {
	msg, status, err := s.aiCompletion(ctx, messages, nil, opts)
	if err != nil {
		return "", status, err
	}
	return msg.Content, status, nil
}

// AIToolCall 模型返回的一次工具调用（OpenAI 兼容 function calling）
type AIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// AIAssistantMessage 模型回复：文字与工具调用（二者可同时出现）
type AIAssistantMessage struct {
	Content      string       `json:"content"`
	FinishReason string       `json:"-"`
	ToolCalls    []AIToolCall `json:"tool_calls,omitempty"`
}

// AIChatWithTools 带工具的对话调用。messages 为原样透传的消息数组（可含 assistant 的 tool_calls 与 role=tool 的结果）。
func (s *WorkbenchService) AIChatWithTools(ctx context.Context, messages any, tools any, opts AIChatOptions) (AIAssistantMessage, error) {
	msg, _, err := s.aiCompletion(ctx, messages, tools, opts)
	return msg, err
}

func (s *WorkbenchService) aiCompletion(ctx context.Context, messages any, tools any, opts AIChatOptions) (AIAssistantMessage, int, error) {
	var none AIAssistantMessage
	cfg := opts.Config
	if cfg == nil {
		cfg = s.accountStore.GetAIConfig()
	}
	if cfg == nil || cfg.BaseURL == "" || cfg.APIKey == "" || cfg.Model == "" {
		return none, 0, ErrAINotConfigured
	}
	key := cfg.APIKey
	scrub := func(msg string) string { return strings.ReplaceAll(msg, key, "****") }
	temp := aiTemp(cfg)
	if opts.Temperature != nil {
		temp = *opts.Temperature
	}
	body := map[string]interface{}{"model": cfg.Model, "messages": messages, "temperature": temp}
	if opts.MaxTokens > 0 {
		body["max_tokens"] = opts.MaxTokens
	}
	if tools != nil {
		body["tools"] = tools
	}
	// DeepSeek shares the completion budget between reasoning and visible output.
	// Tool chat also stores only visible messages across turns.
	if opts.NoThinking || tools != nil {
		upstream, _ := url.Parse(cfg.BaseURL)
		isDeepSeekHost := upstream != nil && strings.EqualFold(upstream.Hostname(), "api.deepseek.com")
		isDeepSeekModel := strings.Contains(strings.ToLower(cfg.Model), "deepseek")
		if isDeepSeekHost || (opts.NoThinking && isDeepSeekModel) {
			body["thinking"] = map[string]string{"type": "disabled"}
		}
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return none, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(max(aiTimeout(cfg), opts.TimeoutSeconds))*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatEndpoint(cfg.BaseURL), bytes.NewReader(buf))
	if err != nil {
		return none, 0, errors.New(scrub("构造请求失败: " + err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	req, scrubProxy := netproxy.Track(req)
	redact := func(msg string) string { return scrub(scrubProxy(msg)) }
	client, _ := s.proxyClients()
	resp, err := client.Do(req)
	if err != nil {
		return none, 0, errors.New(redact("请求失败: " + err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out struct {
		Choices []struct {
			Message      AIAssistantMessage `json:"message"`
			FinishReason string             `json:"finish_reason"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := ""
		if out.Error != nil {
			msg = out.Error.Message
			if out.Error.Type == "invalid_request_error" || out.Error.Code == "invalid_request_error" {
				msg = "invalid_request_error: " + msg
			}
		}
		if msg == "" {
			r := []rune(strings.TrimSpace(redact(string(raw))))
			if len(r) > 300 {
				r = r[:300]
			}
			msg = string(r)
		}
		return none, resp.StatusCode, errors.New(redact(fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg)))
	}
	if len(out.Choices) == 0 {
		return none, resp.StatusCode, errors.New("返回内容中没有 choices")
	}
	choice := out.Choices[0]
	choice.Message.FinishReason = choice.FinishReason
	return choice.Message, resp.StatusCode, nil
}
