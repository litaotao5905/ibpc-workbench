package knowledge_test

import (
	"context"
	"fmt"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
)

func ExampleSearcher() {
	var searcher knowledge.Searcher = knowledgetest.SearchFunc(func(_ context.Context, project, user string, scope knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
		if project != "project-1" || user != "ou_viewer" || scope.Feature != "issue-assist" {
			return knowledge.Result{}, knowledge.ErrAccessDenied
		}
		return knowledge.Result{Coverage: knowledge.CoveragePartial}, nil
	})
	result, err := searcher.AuthorizedSearch(context.Background(), "project-1", "ou_viewer",
		knowledge.Scope{Feature: "issue-assist", SourceTypes: []knowledge.SourceType{knowledge.SourceList}},
		knowledge.Query{Text: "接口", Fields: map[string]string{"状态": "待处理"}})
	if err == nil {
		fmt.Println(result.Coverage)
	}
	// Output: partial
}
