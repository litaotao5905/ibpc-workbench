package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

func TestTicketSimilarTitleFallsBackToVisibleText(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	scope, err := svc.ticketScope(user, list)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetTicketAuthorizedSearch(func(_ context.Context, req TicketSearchRequest) (TicketSearchResult, error) {
		return TicketSearchResult{Hits: []TicketSearchHit{{
			ProjectID: req.ProjectID, OpenID: req.OpenID, SourceID: req.ListID, RecordID: "rec_visible",
			URL: "https://tenant.feishu.cn/record/fixture",
		}}}, nil
	})
	scope.visible.Fields = []model.ListField{
		{Name: "内部字段", Type: 1, ReadOnly: true}, {Name: "问题详情", Type: 1},
		{Name: "问题描述", Type: 1, Primary: true}, {Name: "配置标题", Type: 1},
		{Name: "摘要", Type: 1}, {Name: "编号", Type: 2},
	}
	scope.list.SummaryField = "摘要"
	row := map[string]string{
		"内部字段": "内部文本", "问题详情": "工作台反馈入口无法打开", "藏列": "禁止引用",
		"问题描述": "反馈入口\n打不开", "配置标题": "专用标题", "摘要": "简要问题", "编号": "1234",
	}
	scope.visible.Records[0].Fields = row
	for _, tc := range []struct {
		name, configTitle, primary, summary, description, want string
	}{
		{"configured title", "配置标题", "反馈入口\n打不开", "简要问题", "工作台反馈入口无法打开", "专用标题"},
		{"unset title", "", "反馈入口\n打不开", "简要问题", "工作台反馈入口无法打开", "反馈入口 打不开"},
		{"hidden title", "藏列", "反馈入口\n打不开", "简要问题", "工作台反馈入口无法打开", "反馈入口 打不开"},
		{"non-text title", "编号", "　\t", "简要问题", "工作台反馈入口无法打开", "简要问题"},
		{"first text", "缺失", "\u200b", "", "工作台反馈入口无法打开", "工作台反馈入口无法打开"},
		{"empty fallback", "缺失", "", "", "", "清单历史条目"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope.list.TitleField = tc.configTitle
			if tc.name == "empty fallback" {
				row["配置标题"] = ""
			}
			row["问题描述"], row["摘要"], row["问题详情"] = tc.primary, tc.summary, tc.description
			got, warning := svc.ticketSimilar(context.Background(), scope, user.OpenID, "反馈入口打不开，帮我提单")
			if warning != nil || len(got) != 1 || got[0].Title != tc.want || !got[0].Uncertain {
				t.Fatalf("citation = %+v, %+v", got, warning)
			}
			if tc.name == "unset title" && !strings.Contains(got[0].Reason, "反馈入口") {
				t.Fatalf("similarity reason did not use the selected title: %+v", got[0])
			}
		})
	}
}

func TestTicketAgentKnowledgeFactoryUsesProjectScopeInOrdinaryBuild(t *testing.T) {
	mock, store, user, list := ticketFixture(t)
	view, err := mock.ticketScope(user, list)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.AppConfig{Server: config.ServerConfig{DataDir: mock.cfg.Snapshot().Server.DataDir}}
	root := NewWorkbenchService(cfg, store)
	two := &WorkbenchService{cfg: cfg, projectID: "other", rootService: root}
	ctx := context.Background()
	var factoryCalls []*WorkbenchService
	root.SetTicketAuthorizedSearchFactory(func(project *WorkbenchService) TicketAuthorizedSearch {
		factoryCalls = append(factoryCalls, project)
		return func(_ context.Context, req TicketSearchRequest) (TicketSearchResult, error) {
			if req.Feature != TicketKnowledgeFeature || req.OpenID != user.OpenID || req.ListID != list {
				t.Fatalf("wrong query scope: %+v", req)
			}
			if project == two {
				return TicketSearchResult{Hits: []TicketSearchHit{{RecordID: "rec_visible"}}}, errors.New("permission revoked")
			}
			return TicketSearchResult{Hits: []TicketSearchHit{
				{ProjectID: req.ProjectID, OpenID: req.OpenID, SourceID: req.ListID, RecordID: "rec_visible",
					URL: "https://tenant.feishu.cn/base/demo?record=rec_visible"},
			}}, nil
		}
	})
	for n := 0; n < 2; n++ {
		allowed, warning := root.ticketSimilar(ctx, view, user.OpenID, "登录异常")
		if len(allowed) != 1 || warning != nil {
			t.Fatalf("ordinary build with bound search = %+v %+v", allowed, warning)
		}
	}
	view.projectID = "other"
	denied, warning := two.ticketSimilar(ctx, view, user.OpenID, "登录异常")
	if len(denied) != 0 || warning == nil || warning.Code != "similar_search_unavailable" {
		t.Fatalf("revoked project gateway result = %+v %+v", denied, warning)
	}
	if len(factoryCalls) != 2 || factoryCalls[0] != root || factoryCalls[1] != two {
		t.Fatalf("gateway was not reused per project: %v", factoryCalls)
	}
}
