package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

const (
	ticketTurnLifetime  = 170 * time.Second
	ticketTurnsPerDraft = 128

	TicketTurnPending   = "pending"
	TicketTurnApplied   = "applied"
	TicketTurnRetryable = "retryable"
	TicketTurnConflict  = "conflict"
)

type ticketTurn struct {
	Digest   [32]byte        `json:"digest"`
	Scope    [32]byte        `json:"scope"`
	Status   string          `json:"status"`
	Revision int64           `json:"revision"`
	Deadline time.Time       `json:"deadline,omitempty"`
	Warnings []TicketWarning `json:"warnings,omitempty"`
}

func ticketTurnDigest(req TicketAgentRequest, files []ListAttachment) ([32]byte, error) {
	type attachmentDigest struct {
		Name   string
		Digest [32]byte
	}
	attachments := make([]attachmentDigest, 0, len(files))
	for _, file := range files {
		attachments = append(attachments, attachmentDigest{file.Name, sha256.Sum256(file.Data)})
	}
	// The endpoint path already binds the operation to this list.
	req.ClientTurnID = ""
	req.ListID = ""
	if len(req.CurrentFields) == 0 {
		req.CurrentFields = nil
	}
	if len(req.History) == 0 {
		req.History = nil
	}
	raw, err := json.Marshal(struct {
		Request     TicketAgentRequest
		Attachments []attachmentDigest
	}{req, attachments})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func (d *ticketDraft) completeTurn(id, status string, warnings ...TicketWarning) ticketTurn {
	turn := d.Turns[id]
	if id != "" {
		turn.Status = status
		turn.Revision = d.Revision
		turn.Deadline = time.Time{}
		turn.Warnings = warnings
		d.Turns[id] = turn
	}
	return turn
}

func withTicketTurn(res TicketAgentResponse, id string, turn ticketTurn) TicketAgentResponse {
	if id != "" {
		res.ClientTurnID = id
		res.TurnStatus = turn.Status
		res.TurnRevision = turn.Revision
	}
	return res
}

// Recover only within the current authorization stamp. Evidence is intentionally
// absent from recovery receipts because it needs a separate live search.
func (scope ticketScope) recoverTurn(draft *ticketDraft, id string, changed bool) (TicketAgentResponse, bool) {
	turn := draft.Turns[id]
	res := scope.response(*draft)
	if turn.Scope != scope.stamp {
		turn.Status = TicketTurnConflict
		return withTicketTurn(res, id, turn), changed
	}
	if turn.Status == TicketTurnPending && !time.Now().Before(turn.Deadline) {
		draft.endPendingTurn(id, context.DeadlineExceeded)
		turn = draft.Turns[id]
		changed = true
	}
	if turn.Revision == draft.Revision {
		res.Warnings = append(res.Warnings, turn.Warnings...)
		if len(turn.Warnings) > 0 || turn.Status == TicketTurnPending {
			res.ReadyToSubmit = false
		}
		if turn.Status == TicketTurnApplied {
			for name, field := range draft.Fields {
				if field.Source == "ai" && field.ModifiedRevision == turn.Revision {
					res.FieldChanges[name] = field.Value
				}
			}
		}
	}
	return withTicketTurn(res, id, turn), changed
}

// An accepted turn stays recoverable if a later authorization check or the
// server deadline prevents delivering a response. No draft data is read out here.
func stopPendingTicketTurn(path, draftID, id string, cause error) {
	_, _ = editTicketDraft(path, draftID, "", func(draft *ticketDraft) (TicketAgentResponse, bool, error) {
		if draft.Turns[id].Status != TicketTurnPending {
			return TicketAgentResponse{}, false, nil
		}
		draft.endPendingTurn(id, cause)
		return TicketAgentResponse{}, true, nil
	})
}

func (d *ticketDraft) endPendingTurn(id string, cause error) {
	turn := d.Turns[id]
	turn.Deadline = time.Time{}
	turn.Status = TicketTurnConflict
	if turn.Revision == d.Revision {
		turn.Status = TicketTurnRetryable
		turn.Warnings = []TicketWarning{ticketRunWarning(cause)}
	}
	d.Turns[id] = turn
}

func (d ticketDraft) hasPendingTurn(now time.Time) bool {
	for _, turn := range d.Turns {
		if turn.Status == TicketTurnPending && now.Before(turn.Deadline) {
			return true
		}
	}
	return false
}

func reserveTicketTurn(draft *ticketDraft, id string, turn ticketTurn) {
	if draft.Turns == nil {
		draft.Turns = make(map[string]ticketTurn)
	}
	draft.Turns[id] = turn
}
