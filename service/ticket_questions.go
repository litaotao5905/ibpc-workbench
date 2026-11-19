package service

import (
	"slices"
	"strings"
)

const ticketQuestionLimit = 3

// Order missing required fields ahead of other questions. Keep deferred field
// questions in the draft so they can surface as earlier fields are answered.
func (scope ticketScope) ticketQuestions(draft ticketDraft, groups ...[]TicketQuestion) []TicketQuestion {
	questions := make(map[string]TicketQuestion)
	var order []string
	key := func(message string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.TrimRight(message, "？?。.!！")), ""))
	}
	for _, group := range groups {
		for _, q := range group {
			q.Message = clipRunes(strings.TrimSpace(q.Message), 240)
			if key(q.Message) == "" || questions[q.Field].Message != "" {
				continue
			}
			if q.Field != "" && !scope.ticketFieldNeedsAnswer(draft, q.Field) {
				continue
			}
			questions[q.Field] = q
			if q.Field != "" {
				order = append(order, q.Field)
			}
		}
	}

	result := make([]TicketQuestion, 0)
	seen := make(map[string]bool)
	add := func(q TicketQuestion) {
		text := key(q.Message)
		if text != "" && !seen[text] {
			seen[text] = true
			result = append(result, q)
		}
	}
	for _, name := range scope.required {
		if !scope.ticketFieldNeedsAnswer(draft, name) {
			continue
		}
		q := questions[name]
		if text := key(q.Message); text == "" || seen[text] {
			prompt := "请补充"
			if strings.TrimSpace(draft.Fields[name].Value) != "" {
				prompt = "请核对"
			}
			q = TicketQuestion{Field: name, Message: prompt + name + "。"}
		}
		add(q)
		delete(questions, name)
	}
	for _, name := range order {
		add(questions[name])
	}
	if len(result) == 0 {
		add(questions[""])
	}
	return result
}

func (scope ticketScope) ticketFieldNeedsAnswer(draft ticketDraft, name string) bool {
	field, ok := scope.fields[name]
	if !ok {
		return false
	}
	value := draft.Fields[name]
	if strings.TrimSpace(value.Value) == "" {
		return !value.Confirmed || slices.Contains(scope.required, name)
	}
	_, err := scope.normalize(field, value.Value)
	return err != nil
}

func (scope ticketScope) responseQuestions(draft ticketDraft) []TicketQuestion {
	questions := scope.ticketQuestions(draft, draft.Questions)
	return questions[:min(len(questions), ticketQuestionLimit)]
}
