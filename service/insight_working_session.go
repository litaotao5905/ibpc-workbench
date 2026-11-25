package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	InsightWorkingSessionMaxTurns = 16
	InsightWorkingSessionMaxBytes = 512 << 10
	insightWorkingSessionTTL      = 24 * time.Hour
)

var (
	ErrInsightWorkingSessionInvalid = errors.New("对话记录无效或超过 16 条、512 KB 上限")
	insightWorkingSessionMu         sync.Mutex
)

type InsightWorkingTurn struct {
	Role              string `json:"role"`
	Content           string `json:"content"`
	AttachmentContext string `json:"attachment_context,omitempty"`
	ReportTitle       string `json:"report_title,omitempty"`
	ReportSummary     string `json:"report_summary,omitempty"`
	ReportHTML        string `json:"report_html,omitempty"`
	ReportTemporary   bool   `json:"report_temporary,omitempty"`
}

type InsightWorkingSession struct {
	Turns     []InsightWorkingTurn `json:"turns"`
	UpdatedAt time.Time            `json:"updated_at"`
}

func insightWorkingSessionPath(dataDir, projectID, openID string) string {
	sum := sha256.Sum256([]byte(normalizeInsightProjectID(projectID) + "\x00" + openID))
	return filepath.Join(dataDir, "insight-working-session", hex.EncodeToString(sum[:])+".json")
}

func (s *WorkbenchService) GetInsightWorkingSession(projectID, openID string, now time.Time) (*InsightWorkingSession, error) {
	if openID == "" {
		return nil, ErrInsightWorkingSessionInvalid
	}
	path := insightWorkingSessionPath(s.rootDataDir(), projectID, openID)
	insightWorkingSessionMu.Lock()
	defer insightWorkingSessionMu.Unlock()

	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var session InsightWorkingSession
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, err
	}
	if !now.Before(session.UpdatedAt.Add(insightWorkingSessionTTL)) {
		_ = os.Remove(path)
		return nil, nil
	}
	return &session, nil
}

func (s *WorkbenchService) SaveInsightWorkingSession(projectID, openID string, turns []InsightWorkingTurn, now time.Time) error {
	if openID == "" || turns == nil || len(turns) > InsightWorkingSessionMaxTurns {
		return ErrInsightWorkingSessionInvalid
	}
	for _, turn := range turns {
		switch turn.Role {
		case "user":
			if turn.ReportHTML != "" || turn.ReportTitle != "" || turn.ReportSummary != "" || turn.ReportTemporary {
				return ErrInsightWorkingSessionInvalid
			}
		case "assistant":
			if turn.AttachmentContext != "" {
				return ErrInsightWorkingSessionInvalid
			}
		default:
			return ErrInsightWorkingSessionInvalid
		}
	}
	session := InsightWorkingSession{Turns: turns, UpdatedAt: now.UTC()}
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	if len(raw) > InsightWorkingSessionMaxBytes {
		return ErrInsightWorkingSessionInvalid
	}
	path := insightWorkingSessionPath(s.rootDataDir(), projectID, openID)
	insightWorkingSessionMu.Lock()
	defer insightWorkingSessionMu.Unlock()
	return writeInsightJSONAtomic(path, json.RawMessage(raw))
}

func (s *WorkbenchService) DeleteInsightWorkingSession(projectID, openID string) error {
	if openID == "" {
		return ErrInsightWorkingSessionInvalid
	}
	path := insightWorkingSessionPath(s.rootDataDir(), projectID, openID)
	insightWorkingSessionMu.Lock()
	defer insightWorkingSessionMu.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
