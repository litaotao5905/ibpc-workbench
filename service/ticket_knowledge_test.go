package service

import (
	"context"
	"errors"
	"testing"

	"ibpc-workbench/config"
)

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
