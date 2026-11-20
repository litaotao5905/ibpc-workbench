package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	ticketDraftTTL     = 7 * 24 * time.Hour
	ticketDraftLimit   = 16
	ticketHistoryLimit = 20
)

var (
	ErrTicketDraftNotFound = errors.New("草稿不存在或已过期")
	ErrTicketDraftConflict = errors.New("草稿已更新，请使用最新版本")
	ErrTicketTurnIDReused  = errors.New("该轮次编号已用于不同的请求")
	ErrTicketAccess        = errors.New("无权使用此清单的智能提单")
	ticketDraftMu          sync.Mutex
)

type TicketAgentRequest struct {
	ClientTurnID  string            `json:"client_turn_id,omitempty"`
	DraftID       string            `json:"draft_id"`
	DraftRevision int64             `json:"draft_revision"`
	ListID        string            `json:"list_id"`
	Message       string            `json:"message"`
	CurrentFields map[string]string `json:"current_fields"`
	History       []ChatMessage     `json:"history"`
}

type TicketField struct {
	Value            string `json:"value"`
	Source           string `json:"source"`
	Confirmed        bool   `json:"confirmed"`
	ModifiedRevision int64  `json:"modified_revision"`
}

type TicketQuestion struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

type TicketWarning struct {
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

type TicketAgentResponse struct {
	ClientTurnID  string                 `json:"client_turn_id,omitempty"`
	TurnStatus    string                 `json:"turn_status,omitempty"`
	TurnRevision  int64                  `json:"turn_revision,omitempty"`
	DraftID       string                 `json:"draft_id"`
	DraftRevision int64                  `json:"draft_revision"`
	Reply         string                 `json:"reply"`
	Thinking      string                 `json:"thinking,omitempty"`
	FieldChanges  map[string]string      `json:"field_changes"`
	Fields        map[string]TicketField `json:"fields"`
	Questions     []TicketQuestion       `json:"questions"`
	Warnings      []TicketWarning        `json:"warnings"`
	Evidence      []TicketEvidence       `json:"evidence"`
	ReadyToSubmit bool                   `json:"ready_to_submit"`
}

type ticketDraft struct {
	Turns     map[string]ticketTurn  `json:"turns,omitempty"`
	ID        string                 `json:"id"`
	Revision  int64                  `json:"revision"`
	UpdatedAt time.Time              `json:"updated_at"`
	Source    [32]byte               `json:"source"`
	Scope     [32]byte               `json:"scope"`
	Fields    map[string]TicketField `json:"fields"`
	History   []ChatMessage          `json:"history"`
	Questions []TicketQuestion       `json:"questions"`
	Reply     string                 `json:"reply"`
}

func ticketDraftID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0xf | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func (s *WorkbenchService) ticketDraftPath(projectID, openID, listID string) string {
	key := sha256.Sum256([]byte(projectID + "\x00" + openID + "\x00" + listID))
	return filepath.Join(s.cfg.Snapshot().Server.DataDir, "ticket-drafts", fmt.Sprintf("%x.json", key))
}

func readTicketDrafts(path string) ([]ticketDraft, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var drafts []ticketDraft
	if err := json.Unmarshal(raw, &drafts); err != nil {
		return nil, err
	}
	now := time.Now()
	active := drafts[:0]
	for _, d := range drafts {
		if now.Sub(d.UpdatedAt) <= ticketDraftTTL {
			active = append(active, d)
		}
	}
	return active, nil
}

// Revisions and file replacement are serialized within the workbench process.
// No model or Feishu call runs with this mutex held.
func writeTicketDraft(path string, drafts []ticketDraft, next ticketDraft) error {
	now := time.Now()
	next.UpdatedAt = now
	active := []ticketDraft{next}
	for _, d := range drafts {
		if d.ID != next.ID && d.hasPendingTurn(now) {
			active = append(active, d)
		}
	}
	if len(active) > ticketDraftLimit {
		return fmt.Errorf("%w：进行中的提单草稿已达上限", ErrListRecordInput)
	}
	for _, d := range drafts {
		if d.ID != next.ID && len(active) < ticketDraftLimit && !d.hasPendingTurn(now) {
			active = append(active, d)
		}
	}
	raw, err := json.Marshal(active)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".draft-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	var syncErr error
	if writeErr == nil {
		syncErr = file.Sync()
	}
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func findTicketDraft(drafts []ticketDraft, id string) (ticketDraft, error) {
	for _, d := range drafts {
		if d.ID == id {
			return d, nil
		}
	}
	return ticketDraft{}, ErrTicketDraftNotFound
}

func (d *ticketDraft) addHistory(messages ...ChatMessage) {
	d.History = append(d.History, messages...)
	if len(d.History) > ticketHistoryLimit {
		d.History = d.History[len(d.History)-ticketHistoryLimit:]
	}
}

// Manual-only edits can supersede an in-flight AI reservation based on the last
// version the browser saw. A newer manual edit to the same field wins.
func (d *ticketDraft) canApplyManual(req TicketAgentRequest) bool {
	if req.DraftRevision > d.Revision {
		return false
	}
	for name := range req.CurrentFields {
		if field := d.Fields[name]; field.Source == "user" && field.ModifiedRevision > req.DraftRevision {
			return false
		}
	}
	return true
}
