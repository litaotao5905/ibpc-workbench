package service

import (
	"context"
	"slices"
	"testing"

	"ibpc-workbench/model"
)

func TestTicketQuestionsPrioritizeMissingFieldsAndDeferExtras(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	scope, err := svc.ticketScope(user, list)
	if err != nil {
		t.Fatal(err)
	}
	scope.required = []string{"标题", "环境"}
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "准备提单", CurrentFields: map[string]string{"产品": "HR2.0"}}
	run := ticketModel(t, `{"in_scope":true,"questions":[
		{"message":"通用问题？"},{"field":"仅系统可编辑","message":"系统字段？"},
		{"field":"其他清单","message":"另一张表？"},{"field":"产品","message":"已有产品？"},
		{"field":"负责人","message":"谁负责？"},{"field":"负责人","message":"重复负责人？"},
		{"field":"金额","message":"涉及多少金额？"},{"field":"标题","message":"现象是什么？"},
		{"field":"环境","message":"生产还是测试？"}]}`, nil)
	load := func(*model.WorkbenchUser, string) (ticketScope, error) { return scope, nil }
	first, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, load)
	if err != nil || !slices.Equal(first.Questions, []TicketQuestion{
		{Field: "标题", Message: "现象是什么？"}, {Field: "环境", Message: "生产还是测试？"}, {Field: "负责人", Message: "谁负责？"},
	}) || first.ReadyToSubmit {
		t.Fatalf("ranked questions = %+v, %v", first, err)
	}
	next := TicketAgentRequest{ClientTurnID: turnB, DraftID: first.DraftID, DraftRevision: first.DraftRevision,
		Message: "登录异常，发生在生产", CurrentFields: map[string]string{"负责人": ""}}
	run = ticketModel(t, `{"in_scope":true,"field_changes":{"标题":"登录异常","环境":"生产"},"questions":[
		{"field":"环境","message":"重复问环境？"},{"field":"标题","message":"重复问标题？"},{"field":"负责人","message":"重复问已清空的可选字段？"}]}`, nil)
	second, err := svc.runTicketTurn(context.Background(), user, list, next, nil, run, load)
	if err != nil || !slices.Equal(second.Questions, []TicketQuestion{{Field: "金额", Message: "涉及多少金额？"}}) {
		t.Fatalf("answered and deferred questions = %+v, %v", second, err)
	}
}

func TestTicketQuestionsDeduplicateTextAndUseOneGenericFallback(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	scope, err := svc.ticketScope(user, list)
	if err != nil {
		t.Fatal(err)
	}
	draft := ticketDraft{Fields: map[string]TicketField{"标题": {Value: "已确认"}}}
	questions := scope.ticketQuestions(draft, []TicketQuestion{
		{Field: "产品", Message: "请确认？"}, {Field: "环境", Message: " 请 确认? "},
		{Message: "需要补充什么？"}, {Message: "还有其他情况？"},
	})
	if !slices.Equal(questions, []TicketQuestion{{Field: "产品", Message: "请确认？"}}) {
		t.Fatalf("deduplicated questions = %+v", questions)
	}
	questions = scope.ticketQuestions(draft, []TicketQuestion{{Message: "需要补充什么？"}, {Message: "还有其他情况？"}})
	if !slices.Equal(questions, []TicketQuestion{{Message: "需要补充什么？"}}) {
		t.Fatalf("generic fallback = %+v", questions)
	}
}
