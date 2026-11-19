//go:build !ibpc_knowledge

package service

// Standalone builds omit the knowledge service from the other feature branch.
func (s *WorkbenchService) newTicketAuthorizedSearch() TicketAuthorizedSearch {
	return nil
}
