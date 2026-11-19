package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ibpc-workbench/piagent"
)

func TestTicketDecodeStructuredPiOutput(t *testing.T) {
	for _, text := range []string{
		`{"intent":"ticket"}`,
		"\ufeff 这是本轮判断：\r\n```JSON\r\n{\"intent\":\"ticket\"}\r\n```\r\n解析结束。",
		"分类结果：{\"intent\":\"ticket\"}\n",
	} {
		if got, err := decodeTicketIntent(text); err != nil || got != "ticket" {
			t.Errorf("intent = %q, %v, output = %q", got, err, text)
		}
	}
	text := "提单结果如下\n```json\n" + `{"in_scope":true,"reply":"遇到 {ERR} 和 [状态]，原文含 \"引号\"","field_changes":{"金额":123,"负责人":[{"id":"ou_ticket_first"}]},"questions":[{"field":"环境","message":"在哪个环境？"}]}` + "\n```"
	got, err := decodeTicketProposal(text)
	if err != nil || !got.InScope || !strings.Contains(got.Reply, "{ERR} 和 [状态]") ||
		string(got.Changes["金额"]) != "123" || len(got.Questions) != 1 {
		t.Fatalf("proposal = %+v, %v", got, err)
	}
	for _, bad := range []string{
		`{}`, `{"in_scope":null}`, `{"in_scope":"true"}`, `{"in_scope":true`,
		`[{"in_scope":true}]`, `{"in_scope":true} {"in_scope":false}`, `{"in_scope":true} [null]`,
		`{"in_scope":true,"IN_SCOPE":false}`, `{"in_scope":true,"tool":"write_record"}`,
		`{"in_scope":true,"field_changes":[]}`, `{"in_scope":true,"field_changes":{"温度":"旧","温度":"新"}}`,
		`{"in_scope":true,"questions":[{"field":"标题","message":"一","message":"二"}]}`,
		`{"in_scope":true,"questions":"应该是数组"}`, strings.Repeat("过长", 32*1024),
	} {
		if _, err := decodeTicketProposal(bad); !errors.Is(err, errTicketModelOutput) {
			t.Errorf("accepted invalid proposal: %.100q, %v", bad, err)
		}
	}
	for _, bad := range []string{`{"intent":"TICKET"}`, `{"intent":"ticket","intent":"other"}`, `{"intent":1}`} {
		if _, err := decodeTicketIntent(bad); !errors.Is(err, errTicketModelOutput) {
			t.Errorf("accepted invalid intent: %q, %v", bad, err)
		}
	}
}

func TestTicketTurnRecoversMalformedPiOutputOncePerStage(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "登录异常", CurrentFields: map[string]string{"标题": "人工确认"}}
	intentCalls, proposalCalls := 0, 0
	run := func(_ context.Context, input PiAgentRequest) (piagent.RunResult, error) {
		if strings.HasPrefix(input.SystemPrompt, ticketIntentPrompt) {
			intentCalls++
			if len(input.Tools) != 0 {
				t.Fatal("format recovery enabled tools during intent classification")
			}
			if intentCalls == 1 {
				return piagent.RunResult{Text: `{"intent":`}, nil
			}
			if !strings.Contains(input.SystemPrompt, ticketJSONRetryPrompt) {
				t.Fatal("retry lacked a format instruction")
			}
			return piagent.RunResult{Text: `分类：{"intent":"ticket"}`}, nil
		}
		proposalCalls++
		if len(input.Tools) != 4 {
			t.Fatal("proposal recovery changed the read-only tool allowlist")
		}
		if proposalCalls == 1 {
			return piagent.RunResult{Text: `{"in_scope":true,"field_changes":[}`}, nil
		}
		return piagent.RunResult{Text: "以下是提单草稿：\n```json\n" +
			`{"in_scope":true,"field_changes":{"标题":"AI 不得覆盖","产品":"HR2.0"}}` + "\n```"}, nil
	}
	res, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || res.TurnStatus != TicketTurnApplied || res.Fields["标题"].Value != "人工确认" ||
		res.FieldChanges["产品"] != "HR2.0" || intentCalls != 2 || proposalCalls != 2 {
		t.Fatalf("recovered turn = %+v, %v (intent=%d proposal=%d)", res, err, intentCalls, proposalCalls)
	}
	replay, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || replay.DraftRevision != res.DraftRevision || intentCalls != 2 || proposalCalls != 2 {
		t.Fatalf("replay ran model again: %+v, %v", replay, err)
	}
}

func TestTicketTurnBadIntentFailsClosedAfterRecovery(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "帮我查其他清单", CurrentFields: map[string]string{"标题": "已保存"}}
	calls := 0
	run := func(_ context.Context, req PiAgentRequest) (piagent.RunResult, error) {
		calls++
		if !strings.HasPrefix(req.SystemPrompt, ticketIntentPrompt) || len(req.Tools) != 0 {
			t.Fatal("invalid intent reached the proposal model")
		}
		return piagent.RunResult{Text: `{"intent":"ticket"} {"intent":"other"}`}, nil
	}
	res, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || calls != 2 || res.TurnStatus != TicketTurnRetryable || res.ReadyToSubmit ||
		!ticketHasWarning(res, "agent_unavailable") || res.Fields["标题"].Value != "已保存" || len(res.FieldChanges) != 0 {
		t.Fatalf("failed gate = %+v, %v, calls=%d", res, err, calls)
	}
	replay, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || replay.TurnStatus != TicketTurnRetryable || calls != 2 {
		t.Fatalf("replayed failure = %+v, %v, calls=%d", replay, err, calls)
	}
}

func TestTicketTurnBadProposalRetainsDraftAndAllowsNewTurn(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "登录异常", CurrentFields: map[string]string{"标题": "人工确认"}}
	calls := 0
	run := ticketModel(t, `{"field_changes":{"产品":"HR2.0"},"questions":[]}`, func(PiAgentRequest) { calls++ })
	failed, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || failed.TurnStatus != TicketTurnRetryable || calls != 2 || failed.ReadyToSubmit ||
		!ticketHasWarning(failed, "agent_unavailable") || len(failed.FieldChanges) != 0 ||
		failed.Fields["产品"].Value != "" || failed.Fields["标题"].Value != "人工确认" {
		t.Fatalf("invalid proposal changed the draft: %+v, %v, calls=%d", failed, err, calls)
	}
	req = TicketAgentRequest{ClientTurnID: turnB, DraftID: failed.DraftID, DraftRevision: failed.DraftRevision, Message: "产品是 HR2.0"}
	run = ticketModel(t, `{"in_scope":true,"field_changes":{"产品":"HR2.0"}}`, func(PiAgentRequest) { calls++ })
	recovered, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || recovered.TurnStatus != TicketTurnApplied || calls != 3 ||
		recovered.FieldChanges["产品"] != "HR2.0" || recovered.Fields["标题"].Value != "人工确认" {
		t.Fatalf("new turn did not recover: %+v, %v, calls=%d", recovered, err, calls)
	}
}
