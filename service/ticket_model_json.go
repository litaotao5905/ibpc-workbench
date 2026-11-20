package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"ibpc-workbench/piagent"
)

const ticketJSONRetryPrompt = "\n上一次的输出无法解析。根据当前输入重新生成，只返回一个符合上述结构的 JSON 对象。"

var errTicketModelOutput = errors.New("提单助手未返回有效的 JSON 对象")

// Keep a single format retry inside the reserved turn and its existing deadline.
func runTicketJSON[T any](ctx context.Context, run func(context.Context, PiAgentRequest) (piagent.RunResult, error), req PiAgentRequest, decode func(string) (T, error)) (T, error) {
	val, _, err := runTicketJSONWithThinking(ctx, run, req, decode)
	return val, err
}

func runTicketJSONWithThinking[T any](ctx context.Context, run func(context.Context, PiAgentRequest) (piagent.RunResult, error), req PiAgentRequest, decode func(string) (T, error)) (T, string, error) {
	var zero T
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, "", err
		}
		result, err := run(ctx, req)
		if err != nil {
			return zero, "", err
		}
		if value, err := decode(result.Text); err == nil {
			return value, strings.TrimSpace(result.Thinking), nil
		}
		req.SystemPrompt += ticketJSONRetryPrompt
	}
	return zero, "", errTicketModelOutput
}

func decodeTicketIntent(text string) (string, error) {
	var wire struct {
		Intent string `json:"intent"`
	}
	if err := decodeTicketJSON(text, &wire); err != nil || (wire.Intent != "ticket" && wire.Intent != "other") {
		return "", errTicketModelOutput
	}
	return wire.Intent, nil
}

func decodeTicketProposal(text string) (ticketProposal, error) {
	var wire struct {
		InScope   *bool                      `json:"in_scope"`
		Reply     string                     `json:"reply"`
		Changes   map[string]json.RawMessage `json:"field_changes"`
		Questions []TicketQuestion           `json:"questions"`
	}
	if err := decodeTicketJSON(text, &wire); err != nil || wire.InScope == nil {
		return ticketProposal{}, errTicketModelOutput
	}
	return ticketProposal{InScope: *wire.InScope, Reply: wire.Reply, Changes: wire.Changes, Questions: wire.Questions}, nil
}

// Pi may wrap its answer in a Markdown fence or a short preamble. Require one
// unambiguous top-level object before validating the typed response.
func decodeTicketJSON(text string, out any) error {
	if len(text) > 64*1024 || !utf8.ValidString(text) {
		return errTicketModelOutput
	}
	start := strings.IndexAny(text, "{}[]")
	if start < 0 || text[start] != '{' {
		return errTicketModelOutput
	}
	body := text[start:]
	scan := json.NewDecoder(strings.NewReader(body))
	scan.UseNumber()
	if err := scanTicketJSONValue(scan, 0); err != nil {
		return errTicketModelOutput
	}
	end := int(scan.InputOffset())
	if strings.ContainsAny(body[end:], "{}[]") {
		return errTicketModelOutput
	}
	decoder := json.NewDecoder(strings.NewReader(body[:end]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return errTicketModelOutput
	}
	return nil
}

// Detect duplicate keys before unmarshaling, where later values would otherwise
// override the original intent, field or answer.
func scanTicketJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return errTicketModelOutput
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if delim != '{' && delim != '[' {
		return errTicketModelOutput
	}
	seen := make(map[string]bool)
	for decoder.More() {
		if delim == '{' {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if depth == 0 {
				name = strings.ToLower(name)
			}
			if !ok || seen[name] {
				return errTicketModelOutput
			}
			seen[name] = true
		}
		if err := scanTicketJSONValue(decoder, depth+1); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
