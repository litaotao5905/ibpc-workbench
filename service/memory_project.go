package service

import (
	"context"
	"sort"
	"strings"
)

// Propose creates a candidate or replaces an existing revision with a candidate.
// Empty text produces an extractive candidate from the exact authorized sources.
func (s *MemoryService) Propose(ctx context.Context, who Actor, id string, in MemoryProposal) (ProjectMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, id != ""); err != nil {
		return ProjectMemory{}, err
	}
	if !validProjectKind(in.Kind) || !validMemoryTrigger(in.Trigger) || (in.IdempotencyKey != "" && !safeMemoryID(in.IdempotencyKey)) {
		return ProjectMemory{}, ErrMemoryInvalid
	}
	if len(in.Sources) == 0 || len(in.Sources) > memoryMaxDependencies || (id != "" && (!safeMemoryID(id) || in.Version == 0)) {
		return ProjectMemory{}, ErrMemoryInvalid
	}
	seen := make(map[MemorySourceRef]bool, len(in.Sources))
	for _, ref := range in.Sources {
		if !validMemoryRef(ref) || seen[ref] {
			return ProjectMemory{}, ErrMemoryInvalid
		}
		seen[ref] = true
	}
	if id == "" && in.Version != 0 {
		return ProjectMemory{}, ErrMemoryInvalid
	}

	creating := id == ""
	sources, err := s.exactSources(ctx, who, MemoryManageFeature, in.Sources)
	if err != nil {
		return ProjectMemory{}, err
	}
	if len(sources) != len(in.Sources) {
		return ProjectMemory{}, ErrMemoryUnverified
	}

	next := ProjectMemory{ID: id, Kind: in.Kind, Status: MemoryCandidate, ProposedBy: who.OpenID, UpdatedAt: s.now(), IdempotencyKey: in.IdempotencyKey, Trigger: in.Trigger}
	var excerpts []string
	for _, ref := range in.Sources {
		evidence := sources[ref]
		next.Dependencies = append(next.Dependencies, evidence.MemoryDependency)
		excerpts = append(excerpts, strings.TrimSpace(evidence.Text))
	}
	next.Text = strings.TrimSpace(in.Text)
	if next.Text == "" {
		next.Text = strings.Join(excerpts, "\n\n")
	}
	if !s.contentSafe(ctx, who, next.Text) {
		return ProjectMemory{}, ErrMemorySensitive
	}
	if in.Text != "" && !memoryExcerptsMatch(next.Text, excerpts) {
		return ProjectMemory{}, ErrMemoryInvalid
	}
	if !s.verifyDependencies(ctx, who, MemoryManageFeature, next.Dependencies) {
		return ProjectMemory{}, ErrMemoryUnverified
	}
	if creating {
		next.ID, err = newMemoryID()
		if err != nil {
			return ProjectMemory{}, err
		}
	}
	err = s.update(ctx, who, MemoryManageFeature, !creating, func(data *memoryDiskState) error {
		prev, exists := data.Project[next.ID]
		if creating && len(data.Project) >= memoryMaxItems {
			return ErrMemoryCapacity
		}
		if (!creating && (!exists || prev.Version != in.Version || prev.Status == MemoryWithdrawn || prev.Status == MemoryInvalid)) || (creating && exists) {
			return ErrMemoryConflict
		}
		if creating && in.IdempotencyKey != "" {
			for _, item := range data.Project {
				if item.IdempotencyKey == in.IdempotencyKey && item.Status != MemoryWithdrawn && item.Status != MemoryInvalid {
					return ErrMemoryConflict
				}
			}
		}
		// A correction may add sources, but must retain every original
		// dependency. Dropping an old dependency requires a new proposal.
		for _, dep := range prev.Dependencies {
			if !seen[dep.MemorySourceRef] {
				return ErrMemoryInvalid
			}
		}
		if !creating {
			next.IdempotencyKey = prev.IdempotencyKey
			if next.Trigger == "" {
				next.Trigger = prev.Trigger
			}
		}
		next.Version = prev.Version + 1
		data.Project[next.ID] = next
		s.audit(data, who, MemoryManageFeature, MemoryAuditEvent{Action: "propose", MemoryID: next.ID, Version: next.Version})
		return nil
	})
	if err != nil {
		return ProjectMemory{}, err
	}
	return next, nil
}

// A manually selected excerpt can contain several paragraphs, each taken from
// a proven source. The request cannot inject prose with untracked dependencies.
func memoryExcerptsMatch(text string, sources []string) bool {
	for _, paragraph := range strings.Split(text, "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		matched := false
		for _, source := range sources {
			if paragraph != "" && strings.Contains(source, paragraph) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (s *MemoryService) ProjectItem(ctx context.Context, who Actor, id string) (ProjectMemory, error) {
	item, _, err := s.projectItem(ctx, who, id)
	return item, err
}

type MemoryCitation struct {
	MemoryDependency
	URL string `json:"url,omitempty"`
}

// ProjectItemSources exposes citations for the currently readable revision.
func (s *MemoryService) ProjectItemSources(ctx context.Context, who Actor, id string) ([]MemoryCitation, error) {
	item, proof, err := s.projectItem(ctx, who, id)
	if err != nil {
		return nil, err
	}
	citations := make([]MemoryCitation, 0, len(item.Dependencies))
	for _, dep := range item.Dependencies {
		citations = append(citations, MemoryCitation{MemoryDependency: dep, URL: proof[dep.MemorySourceRef].URL})
	}
	return citations, nil
}

func (s *MemoryService) projectItem(ctx context.Context, who Actor, id string) (ProjectMemory, map[MemorySourceRef]MemoryEvidence, error) {
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return ProjectMemory{}, nil, err
	}
	if !safeMemoryID(id) {
		return ProjectMemory{}, nil, ErrMemoryInvalid
	}
	if _, err := s.authorizedGateway(); err != nil {
		return ProjectMemory{}, nil, err
	}
	data, err := s.read()
	if err != nil {
		return ProjectMemory{}, nil, err
	}
	item, ok := data.Project[id]
	if !ok {
		return ProjectMemory{}, nil, ErrMemoryMissing
	}
	proof := s.projectItemProof(ctx, who, item)
	if proof == nil {
		return ProjectMemory{}, nil, ErrMemoryMissing
	}
	current, err := s.read()
	if err != nil {
		return ProjectMemory{}, nil, err
	}
	if ctx.Err() != nil || current.Project[id].Version != item.Version || s.authorize(who, MemoryManageFeature, false) != nil ||
		!s.canReadProjectItem(who, item) {
		return ProjectMemory{}, nil, ErrMemoryMissing
	}
	return item, proof, nil
}

func (s *MemoryService) canReadProjectItem(who Actor, item ProjectMemory) bool {
	switch item.Status {
	case MemoryTrusted:
		return true
	case MemoryCandidate, MemoryReturned, MemoryNeedsReview:
		return item.ProposedBy == who.OpenID || s.authorize(who, MemoryManageFeature, true) == nil
	default:
		return false
	}
}

func (s *MemoryService) projectItemProof(ctx context.Context, who Actor, item ProjectMemory) map[MemorySourceRef]MemoryEvidence {
	if !s.canReadProjectItem(who, item) || !s.contentSafe(ctx, who, item.Text) {
		return nil
	}
	if proof := s.memoryDependencyProof(ctx, who, MemoryManageFeature, item.Dependencies); proof != nil {
		return proof
	}
	// A manager may open a review item after the source version changed, but
	// reuse still refuses the old text until it is revised and confirmed.
	if item.Status != MemoryNeedsReview || s.authorize(who, MemoryManageFeature, true) != nil {
		return nil
	}
	refs := make([]MemorySourceRef, 0, len(item.Dependencies))
	for _, dep := range item.Dependencies {
		refs = append(refs, dep.MemorySourceRef)
	}
	verified, err := s.exactSources(ctx, who, MemoryManageFeature, refs)
	if err != nil || len(verified) != len(item.Dependencies) {
		return nil
	}
	return verified
}

func (s *MemoryService) projectItems(data memoryDiskState) []ProjectMemory {
	items := make([]ProjectMemory, 0, len(data.Project))
	for _, item := range data.Project {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items
}

func (s *MemoryService) ProjectItems(ctx context.Context, who Actor) ([]ProjectMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return nil, err
	}
	if _, err := s.authorizedGateway(); err != nil {
		return nil, err
	}
	data, err := s.read()
	if err != nil {
		return nil, err
	}
	items := make([]ProjectMemory, 0)
	for _, item := range s.projectItems(data) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.projectItemProof(ctx, who, item) != nil {
			items = append(items, item)
		}
		if len(items) == memoryMaxReuseLimit {
			break
		}
	}
	data, err = s.read()
	if err != nil {
		return nil, err
	}
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return nil, err
	}
	items = currentProjectItems(data, items)
	visible := items[:0]
	for _, item := range items {
		if s.canReadProjectItem(who, item) {
			visible = append(visible, item)
		}
	}
	return visible, nil
}

func currentProjectItems(data memoryDiskState, items []ProjectMemory) []ProjectMemory {
	out := items[:0]
	for _, item := range items {
		if current := data.Project[item.ID]; current.Version == item.Version {
			out = append(out, item)
		}
	}
	return out
}

func (s *MemoryService) Review(ctx context.Context, who Actor, id string, version uint64) (ProjectMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, true); err != nil {
		return ProjectMemory{}, err
	}
	if version == 0 {
		return ProjectMemory{}, ErrMemoryInvalid
	}
	item, err := s.ProjectItem(ctx, who, id)
	if err != nil {
		return ProjectMemory{}, err
	}
	err = s.update(ctx, who, MemoryManageFeature, true, func(data *memoryDiskState) error {
		prev := data.Project[id]
		if item.Version != version || prev.Version != version || prev.Status != MemoryCandidate {
			return ErrMemoryConflict
		}
		item.Status, item.ReviewedBy, item.UpdatedAt = MemoryTrusted, who.OpenID, s.now()
		item.Version++
		data.Project[id] = item
		s.audit(data, who, MemoryManageFeature, MemoryAuditEvent{Action: "confirm", MemoryID: id, Version: item.Version})
		return nil
	})
	if err != nil {
		return ProjectMemory{}, err
	}
	return item, nil
}

func (s *MemoryService) Withdraw(ctx context.Context, who Actor, id string, version uint64) error {
	if !safeMemoryID(id) || version == 0 {
		return ErrMemoryInvalid
	}
	return s.update(ctx, who, MemoryManageFeature, true, func(data *memoryDiskState) error {
		item, ok := data.Project[id]
		if !ok {
			return ErrMemoryMissing
		}
		if item.Version != version || item.Status == MemoryWithdrawn || item.Status == MemoryInvalid {
			return ErrMemoryConflict
		}
		item.Status, item.Text, item.UpdatedAt = MemoryWithdrawn, "", s.now()
		item.Version++
		data.Project[id] = item
		s.audit(data, who, MemoryManageFeature, MemoryAuditEvent{Action: "withdraw", MemoryID: id, Version: item.Version})
		return nil
	})
}
