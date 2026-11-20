package service

import "strings"

// Query routes describe which tool should answer a question. The planner does
// not call a model and does not accept a caller-supplied project id.
type QueryRoute string

const (
	QueryRouteStructured QueryRoute = "structured"
	QueryRouteDocument   QueryRoute = "document"
	QueryRouteMemory     QueryRoute = "memory"
	QueryRouteTrace      QueryRoute = "trace"
	QueryRouteClarify    QueryRoute = "clarify"
)

const (
	QueryAuthInvalid       = "auth_invalid"
	QueryAccessDenied      = "access_denied"
	QuerySourcesUnverified = "sources_unverified"
	QueryVersionChanged    = "version_changed"
	QueryKnowledgeCoverage = "knowledge_coverage"
	QueryNotFound          = "not_found"
)

type QueryBudget struct {
	MaxLists       int `json:"max_lists"`
	MaxRows        int `json:"max_rows"`
	MaxInputTokens int `json:"max_input_tokens"`
}

type QueryPlan struct {
	ProjectID string      `json:"project_id,omitempty"`
	Route     QueryRoute  `json:"route"`
	Metric    string      `json:"metric,omitempty"`
	Reasons   []string    `json:"reasons"`
	Budget    QueryBudget `json:"budget"`
}

func PlanQuery(question string) QueryPlan {
	question = strings.TrimSpace(question)
	plan := QueryPlan{
		Reasons: []string{},
		Budget:  QueryBudget{MaxLists: structuredMaxLists, MaxRows: structuredMaxRows, MaxInputTokens: 1500},
	}
	if question == "" {
		plan.Route = QueryRouteClarify
		plan.Reasons = append(plan.Reasons, "需要补充要查询的问题")
		return plan
	}
	trace := containsAny(question, "为什么", "怎么解决", "是否验收", "从哪里")
	structured := containsAny(question, "列出", "统计", "多少", "数量", "按负责人", "未验收", "尚未验收", "开发完成", "已完成", "已关闭", "已解决")
	memory := containsAny(question, "以后怎么做", "之前定了", "规定", "项目规范", "记住")
	document := containsAny(question, "文档", "指南", "模板", "Wiki", "wiki", "方案", "章节")
	if containsAny(question, "尚未验收", "未验收", "没有验收") && containsAny(question, "开发完成", "已完成", "已开发", "已合并") {
		plan.Metric = metricDevelopedNotAccepted
		structured = true
	}
	if plan.Metric == "" && containsAny(question, "已关闭", "已解决") && strings.Contains(question, "问题") {
		plan.Metric = metricClosedIssue
		structured = true
	}
	switch {
	case trace && (structured || document || containsAny(question, "验收")):
		plan.Route = QueryRouteTrace
		plan.Reasons = append(plan.Reasons, "跨来源追溯，需要分清开发完成和验收完成")
	case structured:
		plan.Route = QueryRouteStructured
		plan.Reasons = append(plan.Reasons, "结构化筛选或统计，不把整张清单送入模型")
	case memory && !document:
		plan.Route = QueryRouteMemory
		plan.Reasons = append(plan.Reasons, "查询已确认且仍有效的项目记忆")
	case document:
		plan.Route = QueryRouteDocument
		plan.Reasons = append(plan.Reasons, "先按标题、目录和授权来源定位文档")
	case memory:
		plan.Route = QueryRouteMemory
		plan.Reasons = append(plan.Reasons, "查询已确认且仍有效的项目记忆")
	default:
		plan.Route = QueryRouteClarify
		plan.Reasons = append(plan.Reasons, "在已授权范围内无法判断查询方式，需要补充对象或关键词")
	}
	return plan
}

func containsAny(text string, parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(text, part) {
			return true
		}
	}
	return false
}
