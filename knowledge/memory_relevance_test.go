package knowledge

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

const acceptanceMemoryQuery = "只读查询：项目经理查阅指南里提到的标准文档模板包含哪些内容？"

func TestKnowledgeMemoryTextMatcher(t *testing.T) {
	for _, tc := range []struct {
		name, query, text string
		want              bool
	}{
		{"acceptance question", acceptanceMemoryQuery, "项目经理查阅指南：标准文档模板包括项目章程、进度计划和验收记录。", true},
		{"synonyms", acceptanceMemoryQuery, "项目经理查看手册：标准文档范本包含项目章程和验收记录。", true},
		{"keywords", "验收 模板", "归档项目验收样板", true},
		{"mixed and synonym", "SAP S4D 配置文档模板有哪些内容？", "SAP s4d 设定文档范本包含配置记录。", true},
		{"mixed identifier fence", "SAP S4D 配置文档模板有哪些内容？", "SAP S4Q 配置文档模板包含配置记录。", false},
		{"mixed identifier prefix", "SAP S4D 配置文档模板有哪些内容？", "SAP S4DEV 配置文档模板包含配置记录。", false},
		{"mixed identifier punctuation", "HR2.0反馈入口", "最新版（HR2.0）的反馈入口。", true},
		{"mixed identifier version", "HR2.0反馈入口", "最新版（HR2.0.1）的反馈入口。", false},
		{"same guide different topic", acceptanceMemoryQuery, "项目经理查阅指南：这里仅说明审批人与发布周期。", false},
		{"same guide different topic with shorter reference", "项目经理查阅指南中的标准文档模板有哪些？", "项目经理查阅指南：这里仅说明审批人与发布周期。", false},
		{"shorter reference and relevant topic", "项目经理查阅指南里的标准文档模板有哪些？", "项目经理查看手册提供标准文档范本。", true},
		{"one template fragment", acceptanceMemoryQuery, "会议室登记模板包含预约人和借用时间。", false},
		{"question filler", acceptanceMemoryQuery, "以下资料包括哪些内容？项目会议纪要和缺勤名单。", false},
		{"unrelated", acceptanceMemoryQuery, "VPN 无法连接，请刷新网络配置。", false},
		{"unrelated generic 2-gram false positive", "火星基地运维值班表标准模板包含哪些内容？", "项目经理查阅指南：基于过往经验提炼出标准文档模板（调研问卷、蓝图方案、测试用例）。", false},
		{"synonym paraphrase guide", "项目管理标准文档范本包括什么？", "项目经理查阅指南：基于过往经验提炼出标准文档模板（调研问卷、蓝图方案、测试用例）。", true},
		{"existing reordered concepts", "邮件发送失败", "发送邮件后失败", true},
		{"scaffolding only", "请问帮我梳理字段包含哪些内容？", "不相关的正文", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, got := NewTextMatcher(tc.query).Match(tc.text)
			if got != tc.want || (got && score <= 0) {
				t.Fatalf("got match=%v score=%d, want match=%v and a positive score for matches", got, score, tc.want)
			}
		})
	}
}

func TestKnowledgeRankTrustedMemoryProjectCountAndOrder(t *testing.T) {
	const text = "项目经理查看指南：标准文档模板包括进度计划和验收记录"
	candidates := []TrustedMemoryCandidate{
		{ProjectID: "foreign", ID: "same", Text: text},
		{ProjectID: "p", ID: "weaker", Text: "标准文档范本包括验收记录"},
		{ProjectID: "p", ID: "first", Text: text},
		{ProjectID: "p", ID: "second", Text: text},
		{ProjectID: "", ID: "unscoped", Text: text},
		{ProjectID: "p", ID: "", Text: text},
		{ProjectID: "p", ID: "different-topic", Text: "项目经理查看指南仅介绍申请流程"},
	}
	got, err := RankTrustedMemory(context.Background(), "p", acceptanceMemoryQuery, candidates, 2)
	if err != nil || got.Matched != 3 || len(got.Hits) != 2 ||
		got.Hits[0].ID != "first" || got.Hits[1].ID != "second" ||
		got.Hits[0].Score != got.Hits[1].Score {
		t.Fatalf("unexpected ranking and matched count: %+v, %v", got, err)
	}
	got, err = RankTrustedMemory(context.Background(), "p", acceptanceMemoryQuery, candidates, 3)
	if err != nil || len(got.Hits) != 3 || got.Hits[2].Score >= got.Hits[1].Score || got.Hits[2].ID != "weaker" {
		t.Fatalf("guide and focus should outrank focus alone: %+v, %v", got, err)
	}
}

func TestKnowledgeRankTrustedMemoryLimitsAndCancellation(t *testing.T) {
	candidates := make([]TrustedMemoryCandidate, 25)
	for i := range candidates {
		candidates[i] = TrustedMemoryCandidate{ProjectID: "p", ID: fmt.Sprint(i), Text: "模板"}
	}
	for _, tc := range []struct{ requested, returned int }{
		{0, DefaultMemoryMatchLimit}, {1, 1}, {MaxMemoryMatchLimit, MaxMemoryMatchLimit},
	} {
		got, err := RankTrustedMemory(context.Background(), "p", "", candidates, tc.requested)
		if err != nil || got.Matched != len(candidates) || len(got.Hits) != tc.returned ||
			got.Hits[len(got.Hits)-1].ID != fmt.Sprint(tc.returned-1) {
			t.Fatalf("limit %d: %+v, %v", tc.requested, got, err)
		}
	}
	for _, limit := range []int{-1, MaxMemoryMatchLimit + 1} {
		if _, err := RankTrustedMemory(context.Background(), "p", "", candidates, limit); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("limit %d: got %v", limit, err)
		}
	}
	if _, err := RankTrustedMemory(context.Background(), "", "", candidates, 1); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("missing project should fail: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := RankTrustedMemory(ctx, "p", "", candidates, 1)
	if !errors.Is(err, context.Canceled) || got.Matched != 0 || len(got.Hits) != 0 {
		t.Fatalf("canceled ranking exposed results: %+v, %v", got, err)
	}
}

func BenchmarkRankTrustedMemory5000(b *testing.B) {
	candidates := make([]TrustedMemoryCandidate, 5000)
	for i := range candidates {
		text := "每周例会核对项目进度、人员安排、网络接入以及审批待办。"
		if i%10 == 0 {
			text = "项目经理查看手册内的标准文档范本包括进度计划和验收记录。"
		}
		candidates[i] = TrustedMemoryCandidate{ProjectID: "p", ID: fmt.Sprint(i), Text: text}
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := RankTrustedMemory(ctx, "p", acceptanceMemoryQuery, candidates, MaxMemoryMatchLimit)
		if err != nil || got.Matched != 500 || len(got.Hits) != MaxMemoryMatchLimit {
			b.Fatalf("unexpected benchmark results: %+v, %v", got, err)
		}
	}
}
