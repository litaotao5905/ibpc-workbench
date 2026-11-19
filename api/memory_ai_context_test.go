package api

import (
    "strings"
    "testing"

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
                Version: "sha256",
            },
            Text: strings.Repeat("验", 400),
            URL: "https://www.feishu.cn/base/abc?record=rec1",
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
