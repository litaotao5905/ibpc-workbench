package service

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInsightWorkingSessionRoundTripIsolationAndExpiry(t *testing.T) {
	svc := newTestInsightService(t)
	now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	turns := []InsightWorkingTurn{
		{Role: "user", Content: "按负责人汇总", AttachmentContext: "台账.csv 的字段摘要"},
		{Role: "assistant", Content: "## 负责人负荷", ReportTitle: "负荷看板", ReportSummary: "按负责人分组",
			ReportHTML: "<html><body>报告</body></html>", ReportTemporary: true},
	}
	if err := svc.SaveInsightWorkingSession("proj-a", "ou_a", turns, now); err != nil {
		t.Fatal(err)
	}
	for _, scope := range [][2]string{{"proj-a", "ou_b"}, {"proj-b", "ou_a"}} {
		if got, err := svc.GetInsightWorkingSession(scope[0], scope[1], now); err != nil || got != nil {
			t.Fatalf("session leaked into %v: %+v, %v", scope, got, err)
		}
	}
	read := func(at time.Time) *InsightWorkingSession {
		t.Helper()
		session, err := svc.GetInsightWorkingSession("proj-a", "ou_a", at)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	if got := read(now.Add(24*time.Hour - time.Nanosecond)); got == nil || !got.UpdatedAt.Equal(now) || !reflect.DeepEqual(got.Turns, turns) {
		t.Fatalf("session before expiry differs: %+v", got)
	}
	if got := read(now.Add(24 * time.Hour)); got != nil {
		t.Fatalf("session returned at expiry: %+v", got)
	}
	if _, err := os.Stat(insightWorkingSessionPath(svc.rootDataDir(), "proj-a", "ou_a")); !os.IsNotExist(err) {
		t.Fatalf("expired file should be removed: %v", err)
	}

	if err := svc.SaveInsightWorkingSession("proj-a", "ou_a", turns, now); err != nil {
		t.Fatal(err)
	}
	replacement := []InsightWorkingTurn{{Role: "user", Content: "新问题"}}
	later := now.Add(23 * time.Hour)
	if err := svc.SaveInsightWorkingSession("proj-a", "ou_a", replacement, later); err != nil {
		t.Fatal(err)
	}
	if got := read(now.Add(24 * time.Hour)); got == nil || !got.UpdatedAt.Equal(later) || !reflect.DeepEqual(got.Turns, replacement) {
		t.Fatalf("overwrite should replace the turns and refresh expiry: %+v", got)
	}
	for range 2 {
		if err := svc.DeleteInsightWorkingSession("proj-a", "ou_a"); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(later); got != nil {
		t.Fatalf("deleted session returned: %+v", got)
	}
}

func TestInsightWorkingSessionRejectsInvalidPayload(t *testing.T) {
	svc := newTestInsightService(t)
	now := time.Now()
	for _, tc := range []struct {
		name  string
		turns []InsightWorkingTurn
	}{
		{"missing turns", nil},
		{"too many turns", make([]InsightWorkingTurn, InsightWorkingSessionMaxTurns+1)},
		{"invalid role", []InsightWorkingTurn{{Role: "system", Content: "instructions"}}},
		{"misplaced report", []InsightWorkingTurn{{Role: "user", ReportHTML: "<html>"}}},
		{"too many encoded bytes", []InsightWorkingTurn{{Role: "assistant", Content: strings.Repeat("<", InsightWorkingSessionMaxBytes/6)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := svc.SaveInsightWorkingSession("proj-a", "ou_a", tc.turns, now); !errors.Is(err, ErrInsightWorkingSessionInvalid) {
				t.Fatalf("expected invalid session error, got %v", err)
			}
		})
	}
}
