package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"ibpc-workbench/model"
)

// Bump when the daily brief format changes so cached answers use the current prompt.
const insightDailyBriefVersion = "v2"

var (
	insightDailyMu      sync.Mutex
	insightCacheDateDir = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func (s *WorkbenchService) rootDataDir() string {
	return s.memoryRoot().cfg.Snapshot().Server.DataDir
}

func normalizeInsightProjectID(projectID string) string {
	if projectID == "" {
		return "default"
	}
	return projectID
}

func writeInsightJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func insightDailyBriefPath(dataDir, projectID, openID, lens, dateStr string) string {
	projectID = normalizeInsightProjectID(projectID)
	sum := sha256.Sum256([]byte(projectID + "\x00" + openID + "\x00" + lens + "\x00" + insightDailyBriefVersion))
	return filepath.Join(dataDir, "insight-daily-cache", dateStr, hex.EncodeToString(sum[:16])+".json")
}

func pruneInsightDailyCacheLocked(baseDir, keepDate string) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if insightCacheDateDir.MatchString(name) && name != keepDate {
			_ = os.RemoveAll(filepath.Join(baseDir, name))
		}
	}
}

// GetInsightDailyBrief returns the current natural day's cached brief scoped by
// project + viewer open_id + lens, or false on miss/error.
func (s *WorkbenchService) GetInsightDailyBrief(projectID, openID, lens string, now time.Time) (*model.InsightAnswer, bool) {
	if openID == "" || lens == "" {
		return nil, false
	}
	dateStr := now.In(cellTZ).Format("2006-01-02")
	path := insightDailyBriefPath(s.rootDataDir(), projectID, openID, lens, dateStr)

	insightDailyMu.Lock()
	defer insightDailyMu.Unlock()

	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var ans model.InsightAnswer
	if err := json.Unmarshal(b, &ans); err != nil {
		return nil, false
	}
	if ans.Markdown == "" && ans.Summary == "" {
		return nil, false
	}
	ans.Cached = true
	ans.CacheDate = dateStr
	return &ans, true
}

// SaveInsightDailyBrief writes the daily brief for the current natural day and prunes prior days.
func (s *WorkbenchService) SaveInsightDailyBrief(projectID, openID, lens string, ans model.InsightAnswer, now time.Time) error {
	if openID == "" || lens == "" {
		return errors.New("invalid insight cache key")
	}
	dateStr := now.In(cellTZ).Format("2006-01-02")
	dataDir := s.rootDataDir()
	path := insightDailyBriefPath(dataDir, projectID, openID, lens, dateStr)

	ans.CacheDate = dateStr
	ans.Cached = false

	insightDailyMu.Lock()
	defer insightDailyMu.Unlock()

	pruneInsightDailyCacheLocked(filepath.Join(dataDir, "insight-daily-cache"), dateStr)
	return writeInsightJSONAtomic(path, ans)
}
