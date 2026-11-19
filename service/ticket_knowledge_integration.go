//go:build ibpc_knowledge

package service

import (
	"context"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

const ticketKnowledgeFeature = "issue-assist"

func (s *WorkbenchService) newTicketAuthorizedSearch() TicketAuthorizedSearch {
	if s.ViewerScopeMockMode() {
		return nil
	}
	authorized := s.NewKnowledgeSearcher(func(_ context.Context, project *model.Project, viewer *model.WorkbenchUser, feature string) bool {
		return feature == ticketKnowledgeFeature && CanAccessProject(project, viewer)
	})
	search := adaptTicketKnowledge(authorized)
	return func(ctx context.Context, req TicketSearchRequest) (TicketSearchResult, error) {
		if list := s.GetListDef(req.ListID); list == nil || !list.Editable {
			return TicketSearchResult{}, knowledge.ErrAccessDenied
		}
		return search(ctx, req)
	}
}

func adaptTicketKnowledge(authorized knowledge.Searcher) TicketAuthorizedSearch {
	return func(ctx context.Context, req TicketSearchRequest) (TicketSearchResult, error) {
		if req.Feature != ticketKnowledgeFeature || req.ProjectID == "" || req.OpenID == "" || req.ListID == "" {
			return TicketSearchResult{}, knowledge.ErrAccessDenied
		}
		result, err := authorized.AuthorizedSearch(ctx, req.ProjectID, req.OpenID, knowledge.Scope{
			Feature: ticketKnowledgeFeature, SourceIDs: []string{req.ListID},
			SourceTypes: []knowledge.SourceType{knowledge.SourceList},
		}, knowledge.Query{Text: req.Text, Limit: req.Limit})
		if err != nil {
			return TicketSearchResult{}, err
		}
		if result.Coverage != knowledge.CoverageComplete && result.Coverage != knowledge.CoveragePartial {
			return TicketSearchResult{}, knowledge.ErrUnavailable
		}
		out := TicketSearchResult{Partial: result.Coverage == knowledge.CoveragePartial}
		for _, hit := range result.Hits {
			if hit.Invalid || hit.Type != knowledge.SourceList {
				continue
			}
			out.Hits = append(out.Hits, TicketSearchHit{
				ProjectID: hit.ProjectID, OpenID: hit.OpenID, SourceID: hit.SourceID,
				RecordID: hit.RecordID, URL: hit.URL,
			})
		}
		return out, nil
	}
}
