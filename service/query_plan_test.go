package service

import (
	"testing"
)

func TestPlanQueryRoutesStructuredBeforeTraceWords(t *testing.T) {
	plan := PlanQuery("列出第三轮整改中已经开发完成但尚未验收的问题，并按负责人统计数量。")
	if plan.Route != QueryRouteStructured || plan.Metric != metricDevelopedNotAccepted {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Budget.MaxRows != structuredMaxRows || plan.ProjectID != "" {
		t.Fatalf("plan leaked a project or dropped the budget: %+v", plan)
	}
	trace := PlanQuery("飞书 Wiki 的 504 超时从哪里发现、做了哪些整改、目前是否验收？")
	if trace.Route != QueryRouteTrace {
		t.Fatalf("trace = %+v", trace)
	}
	if got := PlanQuery("项目经理查阅指南中规定的标准文档模板有哪些？"); got.Route != QueryRouteDocument {
		t.Fatalf("document = %+v", got)
	}
	if got := PlanQuery("之前定了新功能要先登记开发清单吗？"); got.Route != QueryRouteMemory {
		t.Fatalf("memory = %+v", got)
	}
	if got := PlanQuery("   "); got.Route != QueryRouteClarify {
		t.Fatalf("empty = %+v", got)
	}
}

func TestQueryErrorCodesStayDistinct(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{ErrViewerAuthRequired, QueryAuthInvalid},
		{ErrViewerDataUnavailable, QuerySourcesUnverified},
		{ErrViewerSyncBusy, QuerySourcesUnverified},
		{ErrQueryDenied, QueryAccessDenied},
		{ErrListNotFound, QueryNotFound},
		{ErrQueryInvalid, ""},
	}
	for _, tc := range cases {
		if got := QueryErrorCode(tc.err); got != tc.code {
			t.Fatalf("%v -> %q, want %q", tc.err, got, tc.code)
		}
	}
}
