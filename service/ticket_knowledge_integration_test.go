//go:build ibpc_knowledge

package service

import (
	"context"
	"errors"
	"slices"
	"testing"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
)

func TestTicketKnowledgeAuthorizedSearchContract(t *testing.T) {
	input := TicketSearchRequest{ProjectID: "project", OpenID: "ou_viewer", ListID: "list", Feature: ticketKnowledgeFeature, Text: "门户登录异常", Limit: 5}
	sources := knowledge.Source{ProjectID: input.ProjectID, OpenID: input.OpenID, SourceID: input.ListID, Type: knowledge.SourceList}
	hit := knowledge.Chunk{Evidence: knowledge.Evidence{Source: sources, RecordID: "rec_demo", URL: "https://www.feishu.cn/base/demo"}}
	var calls int
	var deny bool
	search := adaptTicketKnowledge(knowledgetest.SearchFunc(func(_ context.Context, project, user string, scope knowledge.Scope, q knowledge.Query) (knowledge.Result, error) {
		calls++
		if project != input.ProjectID || user != input.OpenID || scope.Feature != ticketKnowledgeFeature ||
			!slices.Equal(scope.SourceIDs, []string{input.ListID}) || !slices.Equal(scope.SourceTypes, []knowledge.SourceType{knowledge.SourceList}) ||
			q.Text != input.Text || q.Limit != input.Limit {
			t.Errorf("AuthorizedSearch scope = %s %s %+v %+v", project, user, scope, q)
		}
		invalid := hit
		invalid.Invalid = true
		out := knowledge.Result{Coverage: knowledge.CoveragePartial, Hits: []knowledge.Chunk{invalid, hit}}
		if deny {
			return out, knowledge.ErrAccessDenied
		}
		return out, nil
	}))
	res, err := search(context.Background(), input)
	if err != nil || !res.Partial || len(res.Hits) != 1 || res.Hits[0].RecordID != hit.RecordID {
		t.Fatalf("mapped result = %+v, %v", res, err)
	}
	deny = true
	res, err = search(context.Background(), input)
	if !errors.Is(err, knowledge.ErrAccessDenied) || len(res.Hits) != 0 {
		t.Fatalf("failed authorization should ignore all hits = %+v, %v", res, err)
	}
	input.Feature = "another-feature"
	if _, err := search(context.Background(), input); !errors.Is(err, knowledge.ErrAccessDenied) || calls != 2 {
		t.Fatalf("other feature reached the gateway: calls=%d err=%v", calls, err)
	}
}
