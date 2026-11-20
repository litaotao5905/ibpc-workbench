package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestStructuredQueryAggregatesWithoutLeavingTheProject(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	def := saveQueryList(t, s, "问题清单")
	question := "列出第三轮整改中已经开发完成但尚未验收的问题，并按负责人统计数量。"
	got, err := s.StructuredQuery(ctx, member.OpenID, StructuredQueryInput{
		Question: question, ListID: def.ID, Filters: map[string]string{"轮次": "第三轮"}, GroupBy: "负责人",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Failure != nil || got.Total != 2 || got.Metric != metricDevelopedNotAccepted || got.Coverage != coverageAuthorizedComplete {
		t.Fatalf("result = %+v", got)
	}
	if len(got.Groups) != 2 || got.Groups[0].Count != 1 || got.Groups[1].Count != 1 || len(got.Rows) != 2 {
		t.Fatalf("groups = %+v rows = %+v", got.Groups, got.Rows)
	}
	if _, leaked := got.Rows[0].Fields["标题"]; leaked || got.SourceRefs[0].Type != "feishu_bitable" {
		t.Fatalf("rows leaked unrelated fields or dropped the source: %+v", got.Rows)
	}
	other := &model.Project{Name: "Other", GroupChatID: "oc_query_other", MemberIDs: []string{member.OpenID}}
	if err := s.SaveProject(admin, other); err != nil {
		t.Fatal(err)
	}
	project, _, err := s.ProjectService(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := project.StructuredQuery(ctx, member.OpenID, StructuredQueryInput{ListID: def.ID, Metric: metricDevelopedNotAccepted}); !errors.Is(err, ErrListNotFound) {
		t.Fatalf("other project read the list: %v", err)
	}
}

func TestStructuredQueryRefusesAmbiguousCompletion(t *testing.T) {
	ctx := context.Background()
	s, _, member := memoryTestService(t, true)
	def, err := s.store.CreateListDef(model.ListDef{Name: "问题清单", AppToken: "app", TableID: "tbl"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{{Name: "状态", Type: 1}, {Name: "标题", Type: 1}}
	records := []model.ListRecord{{RecordID: "rec_done", Fields: map[string]string{"状态": "已完成", "标题": "只写了完成"}}}
	if err := s.store.SaveListData(def.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.StructuredQuery(ctx, member.OpenID, StructuredQueryInput{ListID: def.ID, Metric: metricDevelopedNotAccepted})
	if err != nil || got.Failure == nil || got.Failure.Code != QueryKnowledgeCoverage || got.Total != 0 || len(got.Rows) != 0 {
		t.Fatalf("ambiguous result leaked rows: %+v %v", got, err)
	}
}

func TestStructuredQueryMarksPartialCoverage(t *testing.T) {
	ctx := context.Background()
	s, _, member := memoryTestService(t, true)
	def := saveQueryList(t, s, "问题清单")
	if err := s.store.SetListCachePartial(def.ID, true); err != nil {
		t.Fatal(err)
	}
	got, err := s.StructuredQuery(ctx, member.OpenID, StructuredQueryInput{ListID: def.ID, Metric: metricDevelopedNotAccepted})
	if err != nil || got.Coverage != coverageAuthorizedPartial || got.Total != 3 || got.Failure != nil {
		t.Fatalf("partial = %+v %v", got, err)
	}
	if _, err := s.StructuredQuery(ctx, member.OpenID, StructuredQueryInput{ListID: "lst_missing"}); !errors.Is(err, ErrListNotFound) {
		t.Fatalf("missing list: %v", err)
	}
	if _, err := s.StructuredQuery(ctx, "", StructuredQueryInput{ListID: def.ID}); !errors.Is(err, ErrViewerAuthRequired) {
		t.Fatalf("anonymous query: %v", err)
	}
}

func saveQueryList(t *testing.T, s *WorkbenchService, name string) *model.ListDef {
	t.Helper()
	def, err := s.store.CreateListDef(model.ListDef{Name: name, AppToken: "app", TableID: "tbl"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "标题", Type: 1}, {Name: "轮次", Type: 1}, {Name: "开发状态", Type: 1},
		{Name: "验收状态", Type: 1}, {Name: "负责人", Type: 1},
	}
	records := []model.ListRecord{
		{RecordID: "rec_a", Fields: map[string]string{"标题": "甲的问题", "轮次": "第三轮", "开发状态": "开发完成", "验收状态": "未验收", "负责人": "甲"}},
		{RecordID: "rec_b", Fields: map[string]string{"标题": "乙的问题", "轮次": "第三轮", "开发状态": "已合并", "验收状态": "未开始", "负责人": "乙"}},
		{RecordID: "rec_c", Fields: map[string]string{"标题": "已验收", "轮次": "第三轮", "开发状态": "开发完成", "验收状态": "验收通过", "负责人": "甲"}},
		{RecordID: "rec_d", Fields: map[string]string{"标题": "第二轮", "轮次": "第二轮", "开发状态": "开发完成", "验收状态": "未验收", "负责人": "甲"}},
	}
	if err := s.store.SaveListData(def.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	return def
}
