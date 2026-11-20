package service

import (
	"context"
	"errors"
	"testing"
)

func TestGenerateCandidateStaysUntrustedAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	memoryTestGateway(s)
	m := s.Memory()
	in := MemoryCandidateRequest{
		Trigger: "conversation_end", Kind: MemoryLesson, IdempotencyKey: "lesson_key_1",
		Text: "Resolution verified against production behavior.", Sources: []MemorySourceRef{testMemoryDoc},
	}
	first, err := m.GenerateCandidate(ctx, member, in)
	if err != nil || first.Status != MemoryCandidate || first.Deduplicated || first.Trigger != "conversation_end" || first.Kind != MemoryLesson {
		t.Fatalf("generate: %+v %v", first, err)
	}
	if got, err := m.Reuse(ctx, member, MemoryInsightFeature, first.Text, 5); err != nil || len(got.Trusted) != 0 {
		t.Fatalf("candidate was reused: %+v %v", got, err)
	}
	second, err := m.GenerateCandidate(ctx, member, in)
	if err != nil || !second.Deduplicated || second.ID != first.ID || second.Version != first.Version {
		t.Fatalf("duplicate candidate: %+v %v", second, err)
	}
	verified := in
	verified.Trigger = "task_closed"
	verified.IdempotencyKey = "lesson_key_2"
	verified.Text = "已验证成功"
	if _, err := m.GenerateCandidate(ctx, member, verified); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatalf("unverified success became a candidate: %v", err)
	}
	if _, err := m.ReturnCandidate(ctx, member, first.ID, first.Version); !errors.Is(err, ErrMemoryDenied) {
		t.Fatalf("member returned a candidate: %v", err)
	}
	returned, err := m.ReturnCandidate(ctx, admin, first.ID, first.Version)
	if err != nil || returned.Status != MemoryReturned || returned.Version != first.Version+1 {
		t.Fatalf("return: %+v %v", returned, err)
	}
	if _, err := m.Review(ctx, admin, first.ID, returned.Version); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("returned memory was confirmed without revision: %v", err)
	}
}

func TestTrustedMemoryNeedsReviewWhenSourceVersionChanges(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	g := memoryTestGateway(s)
	m := s.Memory()
	candidate, err := m.Propose(ctx, member, "", MemoryProposal{Kind: MemoryRule, Sources: []MemorySourceRef{testMemoryDoc, testMemoryList}})
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := m.Review(ctx, admin, candidate.ID, candidate.Version)
	if err != nil || trusted.Status != MemoryTrusted {
		t.Fatalf("review: %+v %v", trusted, err)
	}
	g.version = "fixture_v2"
	got, err := m.Reuse(ctx, member, MemoryInsightFeature, "Resolution", 5)
	if err != nil || len(got.Trusted) != 0 || got.Failure != QueryVersionChanged {
		t.Fatalf("stale memory reused: %+v %v", got, err)
	}
	item, err := m.ProjectItem(ctx, admin, candidate.ID)
	if err != nil || item.Status != MemoryNeedsReview || item.Version != trusted.Version {
		t.Fatalf("needs review: %+v %v", item, err)
	}
	if _, err := m.ProjectItem(ctx, member, candidate.ID); !errors.Is(err, ErrMemoryMissing) {
		t.Fatalf("member still read the stale rule: %v", err)
	}
	invalid, err := m.InvalidateMemory(ctx, admin, item.ID, item.Version)
	if err != nil || invalid.Status != MemoryInvalid || invalid.Text != "" {
		t.Fatalf("invalidate: %+v %v", invalid, err)
	}
	if _, err := m.Reuse(ctx, admin, MemoryInsightFeature, "Resolution", 5); err != nil {
		t.Fatal(err)
	}
}

func TestPersonalPolicyDefaultsToSuggestion(t *testing.T) {
	ctx := context.Background()
	s, admin, member := memoryTestService(t, true)
	memoryTestGateway(s)
	m := s.Memory()
	policy, err := m.PersonalPolicy(ctx, member)
	if err != nil || !policy.AutoSuggest || len(policy.AutoSaveKinds) != 0 {
		t.Fatalf("default policy: %+v %v", policy, err)
	}
	saved, err := m.SavePersonalPolicy(ctx, member, PersonalMemoryPolicy{AutoSuggest: true, AutoSaveKinds: []MemoryKind{MemoryPreference, MemoryHabit}})
	if err != nil || len(saved.AutoSaveKinds) != 2 {
		t.Fatalf("save policy: %+v %v", saved, err)
	}
	if _, err := m.SavePersonalPolicy(ctx, member, PersonalMemoryPolicy{AutoSaveKinds: []MemoryKind{MemoryResolution}}); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatalf("project kind became a personal auto-save: %v", err)
	}
	if _, err := m.SavePersonalPolicy(ctx, member, PersonalMemoryPolicy{AutoSaveKinds: []MemoryKind{MemoryDraft}}); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatalf("draft became an auto-save category: %v", err)
	}
	adminPolicy, err := m.PersonalPolicy(ctx, admin)
	if err != nil || !adminPolicy.AutoSuggest || len(adminPolicy.AutoSaveKinds) != 0 {
		t.Fatalf("policy leaked across users: %+v %v", adminPolicy, err)
	}
	if _, err := m.SavePersonal(ctx, member, "", PersonalMemoryInput{Kind: MemoryPreference, Text: "优先给出可复制的提示词"}); err != nil {
		t.Fatal(err)
	}
}
