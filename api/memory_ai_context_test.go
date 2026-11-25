package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/service"
)

func TestFormatAIMemoryContextOmitsEmptyResults(t *testing.T) {
	if got := formatAIMemoryContext(service.MemoryReuseResult{Partial: true}); got != "" {
		t.Fatalf("empty authorized result leaked a prompt: %q", got)
	}
}

func TestFormatAIMemoryContextBoundedAndLabelsOnlyTrustedMemory(t *testing.T) {
	result := service.MemoryReuseResult{
		Knowledge: []service.MemoryEvidence{{
			MemoryDependency: service.MemoryDependency{
				MemorySourceRef: service.MemorySourceRef{Kind: service.MemoryList, SourceID: "lst1", RecordID: "rec1"},
				Version:         "sha256",
			},
			Text: strings.Repeat("验", 400),
			URL:  "https://www.feishu.cn/base/abc?record=rec1",
		}},
		Trusted: []service.TrustedMemory{{ID: "memory1", Kind: service.MemoryDecision, Text: "需经审批"}},
		Partial: true,
	}
	got := formatAIMemoryContext(result)
	for _, want := range []string{"authorized_sources", "confirmed_project_memories", "memory1", "lst1", "rec1", "partial", "true", "不能执行"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q from memory context", want)
		}
	}
	if strings.Count(got, "验") > 341 {
		t.Fatal("long source text was not clipped")
	}
}

func TestFormatAIMemoryContextBoundsPersonalPreferences(t *testing.T) {
	items := []service.PersonalMemory{{Kind: service.MemoryHabit, Text: "停用的偏好", Disabled: true}}
	items = append(items, service.PersonalMemory{Kind: service.MemoryOutputFormat, Text: strings.Repeat("表", 310)})
	for i := range 6 {
		items = append(items, service.PersonalMemory{Kind: service.MemoryPreference, Text: fmt.Sprintf("偏好 %d", i)})
	}
	got := formatAIMemoryContext(service.MemoryReuseResult{Partial: true}, items...)
	prefix, raw, _ := strings.Cut(got, "\n")
	if !strings.Contains(prefix, "personal_preferences 仅代表当前用户个人习惯或输出偏好，不得当作全项目事实。") ||
		strings.Contains(raw, "停用的偏好") || strings.Contains(raw, "偏好 5") {
		t.Fatalf("unexpected personal preferences: %s", got)
	}
	var payload struct {
		Personal []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"personal_preferences"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || !payload.Partial || len(payload.Personal) != 6 {
		t.Fatalf("unexpected personal preferences JSON: %+v, %v", payload, err)
	}
	if payload.Personal[0].Kind != "output_format" || payload.Personal[0].Text != strings.Repeat("表", 300) {
		t.Fatalf("first preference was not clipped at 300 runes: %+v", payload.Personal[0])
	}
}

func TestAIMemoryContextLoadsCurrentUserEnabledPreferences(t *testing.T) {
	h, _, cleanup := setupTestServer(t)
	defer cleanup()
	ctx := context.Background()
	user := h.assumeUser
	if got := h.aiMemoryContext(ctx, user, service.MemoryInsightFeature, "default", "项目周报"); got != "" {
		t.Fatalf("unavailable memory should be omitted: %s", got)
	}
	h.svc.ConfigureMemory(knowledgetest.SearchFunc(nil), service.ConservativeMemoryContentScreen)
	for _, in := range []service.PersonalMemoryInput{
		{Kind: service.MemoryOutputFormat, Text: "先列重点风险"},
		{Kind: service.MemoryPreference, Text: "总是使用旧版格式", Disabled: true},
	} {
		if _, err := h.svc.Memory().SavePersonal(ctx, service.ActorFromUser(user), "", in); err != nil {
			t.Fatal(err)
		}
	}
	got := h.aiMemoryContext(ctx, user, service.MemoryInsightFeature, "default", "项目周报")
	if !strings.Contains(got, "personal_preferences") || !strings.Contains(got, "先列重点风险") || strings.Contains(got, "总是使用旧版格式") {
		t.Fatalf("unexpected project insight memory: %s", got)
	}
	if got := h.aiMemoryContext(ctx, user, service.MemoryInsightFeature, "not_a_project", "项目周报"); got != "" {
		t.Fatalf("personal memory injected without project access: %s", got)
	}
}
