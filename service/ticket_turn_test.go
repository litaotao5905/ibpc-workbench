package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/piagent"
	"ibpc-workbench/storage"
)

const (
	turnA = "7d6dfc64-ed73-477f-890b-3a5960981271"
	turnB = "7d6dfc64-ed73-477f-890b-3a5960981272"
)

func TestTicketAgentTurnRecoversLostFirstResponse(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "登录异常"}
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	var attempts int
	run := ticketModel(t, `{"in_scope":true,"reply":"请确认环境","field_changes":{"标题":"登录异常"}}`, func(PiAgentRequest) {
		attempts++
		disconnect()
	})
	first, err := svc.runTicketTurn(ctx, user, list, req, nil, run, svc.ticketScope)
	if err != nil || first.TurnStatus != TicketTurnApplied || first.DraftID == "" || attempts != 1 {
		t.Fatalf("first turn after disconnect = %+v %v attempts=%d", first, err, attempts)
	}

	store, err := storage.NewStore(svc.cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := NewWorkbenchService(svc.cfg, store)
	recovered, err := restarted.GetTicketTurn(user, list, "", turnA)
	if err != nil || recovered.DraftID != first.DraftID || recovered.DraftRevision != first.DraftRevision ||
		recovered.TurnStatus != TicketTurnApplied || recovered.FieldChanges["标题"] != "登录异常" ||
		recovered.Reply != "请确认环境" || len(recovered.Evidence) != 0 {
		t.Fatalf("GET recovery = %+v %v", recovered, err)
	}
	again, err := restarted.runTicketTurn(context.Background(), user, list, req, nil, run, restarted.ticketScope)
	if err != nil || again.DraftID != first.DraftID || again.DraftRevision != first.DraftRevision || attempts != 1 {
		t.Fatalf("POST replay = %+v %v attempts=%d", again, err, attempts)
	}
	req.Message = "不同请求"
	if _, err := restarted.runTicketTurn(context.Background(), user, list, req, nil, run, restarted.ticketScope); !errors.Is(err, ErrTicketTurnIDReused) {
		t.Fatalf("different payload reused turn ID: %v", err)
	}

	other, err := store.UpsertWorkbenchUser("ou_turn_other", "Other", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.GetTicketTurn(other, list, "", turnA); !errors.Is(err, ErrTicketDraftNotFound) {
		t.Fatalf("recovery leaked another viewer's receipt: %v", err)
	}
}

func TestTicketAgentTurnDeduplicatesPendingAndConflict(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "登录异常"}
	running, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var attempts atomic.Int32
	run := ticketModel(t, `{"in_scope":true,"field_changes":{"标题":"AI 标题"}}`, func(PiAgentRequest) {
		if attempts.Add(1) == 1 {
			close(running)
			<-release
		}
	})
	type outcome struct {
		res TicketAgentResponse
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		res, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
		result <- outcome{res, err}
	}()
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("Pi did not start")
	}
	pending, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || pending.TurnStatus != TicketTurnPending || attempts.Load() != 1 {
		t.Fatalf("concurrent replay = %+v %v attempts=%d", pending, err, attempts.Load())
	}
	manual, err := svc.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{
		ClientTurnID: turnB, DraftID: pending.DraftID, DraftRevision: pending.DraftRevision,
		CurrentFields: map[string]string{"标题": "人工标题"},
	}, nil)
	if err != nil || manual.TurnStatus != TicketTurnApplied {
		t.Fatalf("manual edit = %+v %v", manual, err)
	}
	release <- struct{}{}
	got := <-result
	if !errors.Is(got.err, ErrTicketDraftConflict) || got.res.TurnStatus != TicketTurnConflict ||
		got.res.DraftRevision != manual.DraftRevision || got.res.Fields["标题"].Value != "人工标题" ||
		len(got.res.FieldChanges) != 0 {
		t.Fatalf("late Pi result = %+v %v", got.res, got.err)
	}
	replayed, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if !errors.Is(err, ErrTicketDraftConflict) || replayed.TurnStatus != TicketTurnConflict ||
		len(replayed.FieldChanges) != 0 || attempts.Load() != 1 {
		t.Fatalf("conflict replay = %+v %v attempts=%d", replayed, err, attempts.Load())
	}
	recovered, err := svc.GetTicketTurn(user, list, pending.DraftID, turnA)
	if err != nil || recovered.TurnStatus != TicketTurnConflict || recovered.Fields["标题"].Value != "人工标题" {
		t.Fatalf("GET conflict recovery = %+v %v", recovered, err)
	}
}

func TestTicketAgentTurnTimeoutRetryUsesNewID(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, Message: "登录异常",
		CurrentFields: map[string]string{"产品": "HR2.0"}}
	var attempts int
	timeout := func(context.Context, PiAgentRequest) (piagent.RunResult, error) {
		attempts++
		return piagent.RunResult{}, context.DeadlineExceeded
	}
	first, err := svc.runTicketTurn(context.Background(), user, list, req, nil, timeout, svc.ticketScope)
	if err != nil || first.TurnStatus != TicketTurnRetryable || !ticketHasWarning(first, "agent_timeout") {
		t.Fatalf("timeout = %+v %v", first, err)
	}
	same, err := svc.runTicketTurn(context.Background(), user, list, req, nil, timeout, svc.ticketScope)
	if err != nil || same.DraftRevision != first.DraftRevision || same.TurnStatus != TicketTurnRetryable ||
		!ticketHasWarning(same, "agent_timeout") || attempts != 1 {
		t.Fatalf("timeout replay = %+v %v attempts=%d", same, err, attempts)
	}
	retry := TicketAgentRequest{ClientTurnID: turnB, DraftID: first.DraftID,
		DraftRevision: first.DraftRevision, Message: req.Message}
	next, err := svc.runTicketTurn(context.Background(), user, list, retry, nil,
		ticketModel(t, `{"in_scope":true,"field_changes":{"标题":"登录异常"}}`, nil), svc.ticketScope)
	if err != nil || next.TurnStatus != TicketTurnApplied || next.Fields["产品"].Value != "HR2.0" {
		t.Fatalf("fresh retry = %+v %v", next, err)
	}
	old, err := svc.GetTicketTurn(user, list, first.DraftID, turnA)
	if err != nil || old.TurnRevision != first.DraftRevision || old.DraftRevision != next.DraftRevision ||
		len(old.FieldChanges) != 0 || ticketHasWarning(old, "agent_timeout") {
		t.Fatalf("old receipt should not affect newer draft = %+v %v", old, err)
	}
}

func TestTicketAgentTurnExpiryAndScopeRecheck(t *testing.T) {
	svc, store, user, list := ticketFixture(t)
	req := TicketAgentRequest{ClientTurnID: turnA, CurrentFields: map[string]string{"标题": "原始"}}
	saved, err := svc.RunTicketTurn(context.Background(), user, list, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := svc.ticketScope(user, list)
	if err != nil {
		t.Fatal(err)
	}
	path := svc.ticketDraftPath(scope.projectID, user.OpenID, list)
	_, err = editTicketDraft(path, saved.DraftID, "", func(d *ticketDraft) (TicketAgentResponse, bool, error) {
		turn := d.Turns[turnA]
		turn.Status, turn.Deadline = TicketTurnPending, time.Now().Add(-time.Second)
		d.Turns[turnA] = turn
		return TicketAgentResponse{}, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expired, err := svc.GetTicketTurn(user, list, "", turnA)
	if err != nil || expired.TurnStatus != TicketTurnRetryable || !ticketHasWarning(expired, "agent_timeout") {
		t.Fatalf("interrupted process recovery = %+v %v", expired, err)
	}
	// An existing cached draft and receipt cannot substitute for live access.
	online := NewWorkbenchService(&config.AppConfig{Server: config.ServerConfig{DataDir: svc.cfg.Snapshot().Server.DataDir}}, store)
	if denied, err := online.GetTicketTurn(user, list, "", turnA); !errors.Is(err, ErrViewerAuthRequired) || denied.DraftID != "" {
		t.Fatalf("authorization bypass = %+v %v", denied, err)
	}
}

func TestTicketAgentRetainsInFlightDraftWhenLimitReached(t *testing.T) {
	path := t.TempDir() + "/drafts.json"
	now := time.Now()
	saved := make([]ticketDraft, 0, ticketDraftLimit)
	for i := 0; i < ticketDraftLimit; i++ {
		id, err := ticketDraftID()
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, ticketDraft{ID: id, UpdatedAt: now})
	}
	oldest := &saved[len(saved)-1]
	reserveTicketTurn(oldest, turnA, ticketTurn{Status: TicketTurnPending, Deadline: now.Add(time.Minute)})
	if err := writeTicketDraft(path, saved, ticketDraft{ID: "new"}); err != nil {
		t.Fatal(err)
	}
	kept, err := readTicketDrafts(path)
	if err != nil || len(kept) != ticketDraftLimit {
		t.Fatalf("retained drafts = %d %v", len(kept), err)
	}
	if _, err := findTicketDraft(kept, oldest.ID); err != nil {
		t.Fatalf("in-flight first turn was evicted: %v", err)
	}
}
