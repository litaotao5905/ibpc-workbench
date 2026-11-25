package piagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed sidecar/server.mjs
var sidecarScript []byte

// ToolHandler executes a custom tool invoked by Pi Agent inside the caller's Go context.
type ToolHandler func(ctx context.Context, rawArgs json.RawMessage) (string, error)

// ToolSpec describes a custom tool exposed to Pi Agent for a single run.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Handler     ToolHandler    `json:"-"`
}

// ModelConfig configures the OpenAI-compatible LLM used for a single Pi Agent run.
type ModelConfig struct {
	BaseURL        string   `json:"base_url"`
	APIKey         string   `json:"api_key"`
	Model          string   `json:"model"`
	Temperature    *float64 `json:"temperature,omitempty"`
	MaxTokens      int      `json:"max_tokens,omitempty"`
	NoThinking     bool     `json:"no_thinking,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

// HistoryMessage passes prior conversation context into Pi Agent.
type HistoryMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ImageInput passes a base64 image attachment into Pi Agent.
type ImageInput struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

// StreamEvent is a delta or tool lifecycle event from the local sidecar.
type StreamEvent struct {
	Type    string          `json:"type"`
	Delta   string          `json:"delta,omitempty"`
	Name    string          `json:"name,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
}

// RunRequest defines one isolated Pi Agent execution.
type RunRequest struct {
	ModelConfig  ModelConfig
	SystemPrompt string
	History      []HistoryMessage
	Prompt       string
	Images       []ImageInput
	ExtraParts   []any
	Tools        []ToolSpec
	MaxTurns     int
	OnEvent      func(StreamEvent) `json:"-"`
}

// RunResult is returned when Pi Agent completes.
type RunResult struct {
	Text           string
	Thinking       string
	FinishReason   string
	ToolCallsCount int
}

// Runner manages a persistent local Pi Agent Node sidecar and Go tool-callback bridge.
type Runner struct {
	mu           sync.Mutex
	workDir      string
	scriptPath   string
	sidecarURL   string
	sidecarToken string
	cmd          *exec.Cmd

	cbOnce   sync.Once
	cbServer *http.Server
	cbURL    string
	runs     sync.Map // runID -> *activeRun
}

type activeRun struct {
	ctx      context.Context
	token    string
	handlers map[string]ToolHandler
}

// Available reports whether Node.js and @earendil-works/pi-coding-agent exist on this machine.
func Available() bool {
	if _, err := exec.LookPath("node"); err != nil {
		return false
	}
	_, err := findPiPackageRoot()
	return err == nil
}

func findPiPackageRoot() (string, error) {
	if env := strings.TrimSpace(os.Getenv("PI_PACKAGE_ROOT")); env != "" {
		if _, err := os.Stat(filepath.Join(env, "dist", "index.js")); err == nil {
			return env, nil
		}
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		"/usr/local/lib/node_modules/@earendil-works/pi-coding-agent",
		"/usr/lib/node_modules/@earendil-works/pi-coding-agent",
		filepath.Join(home, ".local", "lib", "node_modules", "@earendil-works", "pi-coding-agent"),
		"/opt/homebrew/lib/node_modules/@earendil-works/pi-coding-agent",
	}
	for _, dir := range candidates {
		if _, err := os.Stat(filepath.Join(dir, "dist", "index.js")); err == nil {
			return dir, nil
		}
	}
	return "", errors.New("@earendil-works/pi-coding-agent not found")
}

// NewRunner initializes a Runner storing the extracted sidecar script inside workDir.
func NewRunner(workDir string) (*Runner, error) {
	if strings.TrimSpace(workDir) == "" {
		workDir = os.TempDir()
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sidecar workDir: %w", err)
	}
	dir := filepath.Join(absWorkDir, "pi-sidecar")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create sidecar dir: %w", err)
	}
	scriptPath := filepath.Join(dir, "server.mjs")
	if err := os.WriteFile(scriptPath, sidecarScript, 0o600); err != nil {
		return nil, fmt.Errorf("write sidecar script: %w", err)
	}
	return &Runner{
		workDir:    dir,
		scriptPath: scriptPath,
	}, nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (r *Runner) ensureCallbackServer() error {
	var initErr error
	r.cbOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			initErr = err
			return
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/tool-call", r.handleToolCallback)
		srv := &http.Server{
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
		}
		r.cbServer = srv
		r.cbURL = "http://" + ln.Addr().String() + "/tool-call"
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("⚠️ Pi Agent callback server exited: %v", err)
			}
		}()
	})
	return initErr
}

func (r *Runner) handleToolCallback(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		RunID     string          `json:"run_id"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, 4<<20)).Decode(&payload); err != nil {
		http.Error(w, "invalid tool payload", http.StatusBadRequest)
		return
	}
	val, ok := r.runs.Load(payload.RunID)
	if !ok {
		http.Error(w, "unknown run_id", http.StatusUnauthorized)
		return
	}
	run := val.(*activeRun)
	gotTok := req.Header.Get("X-Callback-Token")
	if subtle.ConstantTimeCompare([]byte(gotTok), []byte(run.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	handler, ok := run.handlers[payload.Name]
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":%q}`, "未知工具: "+payload.Name)
		return
	}
	out, err := handler(run.ctx, payload.Arguments)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		w.WriteHeader(http.StatusOK)
		errJSON, _ := json.Marshal(map[string]string{"error": err.Error()})
		_, _ = w.Write(errJSON)
		return
	}
	_, _ = io.WriteString(w, out)
}

func (r *Runner) ensureSidecar(ctx context.Context) (string, string, error) {
	if err := r.ensureCallbackServer(); err != nil {
		return "", "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.sidecarURL != "" && r.cmd != nil && r.cmd.Process != nil {
		// Quick health probe without blocking.
		hctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(hctx, http.MethodGet, r.sidecarURL+"/health", nil)
		req.Header.Set("X-Sidecar-Token", r.sidecarToken)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return r.sidecarURL, r.sidecarToken, nil
			}
		}
		_ = r.cmd.Process.Kill()
		r.cmd = nil
		r.sidecarURL = ""
	}

	piRoot, err := findPiPackageRoot()
	if err != nil {
		return "", "", err
	}
	token, err := randomHex(24)
	if err != nil {
		return "", "", err
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return "", "", fmt.Errorf("node binary not found: %w", err)
	}

	cmd := exec.Command(nodePath, r.scriptPath)
	cmd.Dir = r.workDir
	cmd.Env = append(os.Environ(),
		"PI_SIDECAR_TOKEN="+token,
		"PI_SIDECAR_PORT=0",
		"PI_PACKAGE_ROOT="+piRoot,
		"PI_OFFLINE=1",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		return "", "", fmt.Errorf("start pi sidecar: %w", err)
	}

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if rest, ok := strings.CutPrefix(line, "PI_SIDECAR_READY "); ok {
				var meta struct {
					Port int `json:"port"`
				}
				if err := json.Unmarshal([]byte(rest), &meta); err == nil && meta.Port > 0 {
					readyCh <- fmt.Sprintf("http://127.0.0.1:%d", meta.Port)
					// Drain remaining stdout so child never blocks on pipe write.
					_, _ = io.Copy(io.Discard, stdout)
					return
				}
			}
		}
		errCh <- fmt.Errorf("pi sidecar exited before ready: %s", strings.TrimSpace(stderrBuf.String()))
	}()

	go func(c *exec.Cmd) {
		_ = c.Wait()
	}(cmd)

	select {
	case sidecarURL := <-readyCh:
		r.cmd = cmd
		r.sidecarURL = sidecarURL
		r.sidecarToken = token
		return sidecarURL, token, nil
	case err := <-errCh:
		_ = cmd.Process.Kill()
		return "", "", err
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		return "", "", fmt.Errorf("pi sidecar start timeout: %s", strings.TrimSpace(stderrBuf.String()))
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return "", "", ctx.Err()
	}
}

// Run executes one ephemeral Pi Agent session with optional custom tools bridged back to Go.
func (r *Runner) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	sidecarURL, sidecarToken, err := r.ensureSidecar(ctx)
	if err != nil {
		return RunResult{}, err
	}

	runID, err := randomHex(16)
	if err != nil {
		return RunResult{}, err
	}
	cbToken, err := randomHex(24)
	if err != nil {
		return RunResult{}, err
	}

	handlers := make(map[string]ToolHandler, len(req.Tools))
	for _, t := range req.Tools {
		if t.Name != "" && t.Handler != nil {
			handlers[t.Name] = t.Handler
		}
	}
	r.runs.Store(runID, &activeRun{
		ctx:      ctx,
		token:    cbToken,
		handlers: handlers,
	})
	defer r.runs.Delete(runID)

	payload := struct {
		RunID         string           `json:"run_id"`
		CallbackURL   string           `json:"callback_url"`
		CallbackToken string           `json:"callback_token"`
		ModelConfig   ModelConfig      `json:"model_config"`
		SystemPrompt  string           `json:"system_prompt"`
		History       []HistoryMessage `json:"history,omitempty"`
		Prompt        string           `json:"prompt"`
		Images        []ImageInput     `json:"images,omitempty"`
		ExtraParts    []any            `json:"extra_parts,omitempty"`
		Tools         []ToolSpec       `json:"tools,omitempty"`
		MaxTurns      int              `json:"max_turns,omitempty"`
		Stream        bool             `json:"stream"`
	}{
		RunID:         runID,
		CallbackURL:   r.cbURL,
		CallbackToken: cbToken,
		ModelConfig:   req.ModelConfig,
		SystemPrompt:  req.SystemPrompt,
		History:       req.History,
		Prompt:        req.Prompt,
		Images:        req.Images,
		ExtraParts:    req.ExtraParts,
		Tools:         req.Tools,
		MaxTurns:      req.MaxTurns,
		Stream:        req.OnEvent != nil,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return RunResult{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sidecarURL+"/run", bytes.NewReader(raw))
	if err != nil {
		return RunResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Sidecar-Token", sidecarToken)

	timeout := 180 * time.Second
	if req.ModelConfig.TimeoutSeconds > 0 {
		timeout = time.Duration(req.ModelConfig.TimeoutSeconds+30) * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(httpReq)
	if err != nil {
		return RunResult{}, redactKeyError(err, req.ModelConfig.APIKey)
	}
	defer resp.Body.Close()

	if req.OnEvent != nil && resp.StatusCode < http.StatusBadRequest {
		return readRunStream(resp.Body, req.OnEvent, req.ModelConfig.APIKey)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return RunResult{}, redactKeyError(err, req.ModelConfig.APIKey)
	}

	var out struct {
		OK             bool   `json:"ok"`
		Text           string `json:"text"`
		Thinking       string `json:"thinking"`
		FinishReason   string `json:"finish_reason"`
		ToolCallsCount int    `json:"tool_calls_count"`
		Error          string `json:"error"`
	}
	if err := json.Unmarshal(bodyBytes, &out); err != nil {
		return RunResult{}, fmt.Errorf("decode pi agent response (status=%d): %w", resp.StatusCode, err)
	}
	if !out.OK || resp.StatusCode >= 400 {
		msg := out.Error
		if msg == "" {
			msg = fmt.Sprintf("pi agent status %d", resp.StatusCode)
		}
		if req.ModelConfig.APIKey != "" {
			msg = strings.ReplaceAll(msg, req.ModelConfig.APIKey, "***")
		}
		return RunResult{}, errors.New(msg)
	}
	return RunResult{
		Text:           out.Text,
		Thinking:       out.Thinking,
		FinishReason:   out.FinishReason,
		ToolCallsCount: out.ToolCallsCount,
	}, nil
}

func readRunStream(body io.Reader, onEvent func(StreamEvent), apiKey string) (RunResult, error) {
	reader := bufio.NewReader(body)
	for {
		raw, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(raw)) != 0 {
			var line struct {
				StreamEvent
				OK             bool   `json:"ok"`
				Error          string `json:"error"`
				Text           string `json:"text"`
				Thinking       string `json:"thinking"`
				FinishReason   string `json:"finish_reason"`
				ToolCallsCount int    `json:"tool_calls_count"`
			}
			if decodeErr := json.Unmarshal(raw, &line); decodeErr != nil {
				return RunResult{}, redactKeyError(fmt.Errorf("decode pi agent stream: %w", decodeErr), apiKey)
			}
			switch line.Type {
			case "thinking_delta", "text_delta", "tool_start", "tool_end":
				onEvent(line.StreamEvent)
			case "result":
				if !line.OK {
					if line.Error == "" {
						line.Error = "pi agent stream reported a failure"
					}
					return RunResult{}, redactKeyError(errors.New(line.Error), apiKey)
				}
				return RunResult{
					Text:           line.Text,
					Thinking:       line.Thinking,
					FinishReason:   line.FinishReason,
					ToolCallsCount: line.ToolCallsCount,
				}, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return RunResult{}, errors.New("pi agent stream ended before the final result")
		}
		if err != nil {
			return RunResult{}, redactKeyError(fmt.Errorf("read pi agent stream: %w", err), apiKey)
		}
	}
}

// Shutdown cleanly terminates the Node sidecar and callback listener.
func (r *Runner) Shutdown() {
	r.mu.Lock()
	cmd := r.cmd
	r.cmd = nil
	r.sidecarURL = ""
	r.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if r.cbServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = r.cbServer.Shutdown(ctx)
	}
}

func redactKeyError(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), apiKey, "***"))
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() > 16<<10 {
		b.buf.Reset()
	}
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
