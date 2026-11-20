package service

import (
	"context"
	"strings"
)

func validProjectKind(kind MemoryKind) bool {
	switch kind {
	case MemoryResolution, MemoryDecision, MemoryAcceptance, MemoryStandard, MemoryArchitecture, MemoryRule, MemoryLesson:
		return true
	default:
		return false
	}
}

func validPersonalKind(kind MemoryKind) bool {
	switch kind {
	case MemoryTerminology, MemoryCommonField, MemoryDraft, MemoryPreference, MemoryHabit, MemoryOutputFormat, MemoryPersonalBackground:
		return true
	default:
		return false
	}
}

func lowRiskPersonalKind(kind MemoryKind) bool {
	switch kind {
	case MemoryTerminology, MemoryCommonField, MemoryPreference, MemoryHabit, MemoryOutputFormat:
		return true
	default:
		return false
	}
}

func validMemoryTrigger(trigger string) bool {
	switch trigger {
	case "", "manual", "conversation_end", "task_closed", "issue_closed":
		return true
	default:
		return false
	}
}

func (s *MemoryService) GenerateCandidate(ctx context.Context, who Actor, in MemoryCandidateRequest) (MemoryCandidateResult, error) {
	if in.Trigger == "" || !validMemoryTrigger(in.Trigger) || !validProjectKind(in.Kind) ||
		(in.IdempotencyKey != "" && !safeMemoryID(in.IdempotencyKey)) {
		return MemoryCandidateResult{}, ErrMemoryInvalid
	}
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return MemoryCandidateResult{}, err
	}
	data, err := s.read()
	if err != nil {
		return MemoryCandidateResult{}, err
	}
	if existing, ok := findMemoryDuplicate(data, in); ok {
		item, err := s.ProjectItem(ctx, who, existing.ID)
		if err != nil {
			return MemoryCandidateResult{}, ErrMemoryConflict
		}
		return MemoryCandidateResult{ProjectMemory: item, Deduplicated: true}, nil
	}
	if in.Trigger == "task_closed" || in.Trigger == "issue_closed" {
		sources, err := s.exactSources(ctx, who, MemoryManageFeature, in.Sources)
		if err != nil {
			return MemoryCandidateResult{}, err
		}
		var evidence strings.Builder
		for _, ref := range in.Sources {
			evidence.WriteString(sources[ref].Text)
			evidence.WriteString("\n")
		}
		candidateText := in.Text
		if strings.TrimSpace(candidateText) == "" {
			candidateText = evidence.String()
		}
		if claimsVerifiedSuccess(candidateText) && !fieldHas(evidence.String(), "验收", "验证通过", "测试通过") {
			return MemoryCandidateResult{}, ErrMemoryInvalid
		}
	}
	item, err := s.Propose(ctx, who, "", MemoryProposal{
		Kind: in.Kind, Text: in.Text, Sources: in.Sources, IdempotencyKey: in.IdempotencyKey, Trigger: in.Trigger,
	})
	if err != nil {
		return MemoryCandidateResult{}, err
	}
	if item.Status != MemoryCandidate {
		return MemoryCandidateResult{}, ErrMemoryConflict
	}
	return MemoryCandidateResult{ProjectMemory: item}, nil
}

func (s *MemoryService) ReturnCandidate(ctx context.Context, who Actor, id string, version uint64) (ProjectMemory, error) {
	return s.transitionMemory(ctx, who, id, version, map[MemoryStatus]bool{MemoryCandidate: true}, MemoryReturned, false, "return")
}

func (s *MemoryService) InvalidateMemory(ctx context.Context, who Actor, id string, version uint64) (ProjectMemory, error) {
	return s.transitionMemory(ctx, who, id, version, map[MemoryStatus]bool{
		MemoryTrusted: true, MemoryNeedsReview: true, MemoryReturned: true,
	}, MemoryInvalid, true, "invalidate")
}

func (s *MemoryService) transitionMemory(ctx context.Context, who Actor, id string, version uint64, from map[MemoryStatus]bool, to MemoryStatus, clearText bool, action string) (ProjectMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, true); err != nil {
		return ProjectMemory{}, err
	}
	if version == 0 || !safeMemoryID(id) {
		return ProjectMemory{}, ErrMemoryInvalid
	}
	item, err := s.ProjectItem(ctx, who, id)
	if err != nil {
		return ProjectMemory{}, err
	}
	err = s.update(ctx, who, MemoryManageFeature, true, func(data *memoryDiskState) error {
		prev, ok := data.Project[id]
		if !ok || prev.Version != version || item.Version != version || !from[prev.Status] {
			return ErrMemoryConflict
		}
		prev.Status, prev.UpdatedAt = to, s.now()
		if clearText {
			prev.Text = ""
		}
		prev.Version++
		data.Project[id] = prev
		item = prev
		s.audit(data, who, MemoryManageFeature, MemoryAuditEvent{Action: action, MemoryID: id, Version: prev.Version})
		return nil
	})
	if err != nil {
		return ProjectMemory{}, err
	}
	return item, nil
}

func (s *MemoryService) PersonalPolicy(ctx context.Context, who Actor) (PersonalMemoryPolicy, error) {
	if err := ctx.Err(); err != nil {
		return PersonalMemoryPolicy{}, err
	}
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return PersonalMemoryPolicy{}, err
	}
	if _, err := s.authorizedGateway(); err != nil {
		return PersonalMemoryPolicy{}, err
	}
	data, err := s.read()
	if err != nil {
		return PersonalMemoryPolicy{}, err
	}
	if policy, ok := data.Policy[who.OpenID]; ok {
		if policy.AutoSaveKinds == nil {
			policy.AutoSaveKinds = []MemoryKind{}
		}
		return policy, nil
	}
	return PersonalMemoryPolicy{AutoSuggest: true, AutoSaveKinds: []MemoryKind{}}, nil
}

func (s *MemoryService) SavePersonalPolicy(ctx context.Context, who Actor, in PersonalMemoryPolicy) (PersonalMemoryPolicy, error) {
	if _, err := s.authorizedGateway(); err != nil {
		return PersonalMemoryPolicy{}, err
	}
	if len(in.AutoSaveKinds) > 6 {
		return PersonalMemoryPolicy{}, ErrMemoryInvalid
	}
	seen := make(map[MemoryKind]bool, len(in.AutoSaveKinds))
	for _, kind := range in.AutoSaveKinds {
		if !lowRiskPersonalKind(kind) || seen[kind] {
			return PersonalMemoryPolicy{}, ErrMemoryInvalid
		}
		seen[kind] = true
	}
	if in.AutoSaveKinds == nil {
		in.AutoSaveKinds = []MemoryKind{}
	}
	err := s.update(ctx, who, MemoryManageFeature, false, func(data *memoryDiskState) error {
		if data.Policy == nil {
			data.Policy = map[string]PersonalMemoryPolicy{}
		}
		data.Policy[who.OpenID] = in
		s.audit(data, who, MemoryManageFeature, MemoryAuditEvent{Action: "personal_policy"})
		return nil
	})
	if err != nil {
		return PersonalMemoryPolicy{}, err
	}
	return in, nil
}

func findMemoryDuplicate(data memoryDiskState, in MemoryCandidateRequest) (ProjectMemory, bool) {
	text := normalizeMemoryText(in.Text)
	for _, item := range data.Project {
		if item.Status == MemoryWithdrawn || item.Status == MemoryInvalid {
			continue
		}
		if in.IdempotencyKey != "" && item.IdempotencyKey == in.IdempotencyKey {
			return item, true
		}
		if item.Kind == in.Kind && normalizeMemoryText(item.Text) == text && sameSourceRefs(item.Dependencies, in.Sources) {
			return item, true
		}
	}
	return ProjectMemory{}, false
}

func normalizeMemoryText(text string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
}

func sameSourceRefs(deps []MemoryDependency, refs []MemorySourceRef) bool {
	if len(deps) != len(refs) || len(refs) == 0 {
		return false
	}
	seen := make(map[MemorySourceRef]int, len(refs))
	for _, ref := range refs {
		seen[ref]++
	}
	for _, dep := range deps {
		seen[dep.MemorySourceRef]--
		if seen[dep.MemorySourceRef] < 0 {
			return false
		}
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

func claimsVerifiedSuccess(text string) bool {
	return fieldHas(text, "已验证成功", "验收通过", "测试通过")
}
