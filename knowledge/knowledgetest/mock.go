// Package knowledgetest supplies an explicitly configured search mock for consumers' tests.
package knowledgetest

import (
	"context"

	"ibpc-workbench/knowledge"
)

type SearchFunc func(context.Context, string, string, knowledge.Scope, knowledge.Query) (knowledge.Result, error)

var _ knowledge.Searcher = SearchFunc(nil)

func (f SearchFunc) AuthorizedSearch(ctx context.Context, projectID, openID string, scope knowledge.Scope, query knowledge.Query) (knowledge.Result, error) {
	if f == nil {
		return knowledge.Result{}, knowledge.ErrAccessDenied
	}
	return f(ctx, projectID, openID, scope, query)
}
