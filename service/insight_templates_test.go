package service

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func newTestInsightService(t *testing.T) *WorkbenchService {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.AppConfig{}
	cfg.Server.DataDir = dir
	cfg.Server.Mock = true
	return NewWorkbenchService(cfg, store)
}

func TestInsightDailyCacheMissesLegacyBrief(t *testing.T) {
	svc := newTestInsightService(t)
	now := time.Date(2026, 11, 24, 9, 30, 0, 0, cellTZ)

	legacyHash := sha256.Sum256([]byte("default\x00ou_user_a\x00pm"))
	legacyPath := filepath.Join(svc.rootDataDir(), "insight-daily-cache", "2026-11-24", hex.EncodeToString(legacyHash[:16])+".json")
	if err := writeInsightJSONAtomic(legacyPath, model.InsightAnswer{Markdown: "## 旧版简报"}); err != nil {
		t.Fatal(err)
	}
	if _, hit := svc.GetInsightDailyBrief("default", "ou_user_a", "pm", now); hit {
		t.Fatal("same-day brief from the unversioned cache must miss")
	}
}

func TestInsightDailyCacheIsolationAndPrune(t *testing.T) {
	svc := newTestInsightService(t)
	day1 := time.Date(2026, 11, 24, 9, 30, 0, 0, cellTZ)
	day2 := time.Date(2026, 11, 25, 8, 15, 0, 0, cellTZ)

	ansA := model.InsightAnswer{
		Title:       "AI 分析",
		Markdown:    "## 风险概览\n\n项目 A 正常",
		Summary:     "项目 A 正常",
		GeneratedAt: day1,
	}
	if err := svc.SaveInsightDailyBrief("default", "ou_user_a", "pm", ansA, day1); err != nil {
		t.Fatal(err)
	}

	got, hit := svc.GetInsightDailyBrief("default", "ou_user_a", "pm", day1.Add(2*time.Hour))
	if !hit || !got.Cached || got.CacheDate != "2026-11-24" || got.Markdown != ansA.Markdown {
		t.Fatalf("expected day1 cache hit, got hit=%v %+v", hit, got)
	}
	if _, hit := svc.GetInsightDailyBrief("default", "ou_user_b", "pm", day1); hit {
		t.Fatal("user B must not hit user A cache")
	}
	if _, hit := svc.GetInsightDailyBrief("proj_2", "ou_user_a", "pm", day1); hit {
		t.Fatal("project 2 must not hit default project cache")
	}
	if _, hit := svc.GetInsightDailyBrief("default", "ou_user_a", "exec", day1); hit {
		t.Fatal("different lens must not hit pm cache")
	}

	// Saving on next natural day should prune prior day's directory automatically.
	ansDay2 := model.InsightAnswer{
		Title:       "AI 分析",
		Markdown:    "## 次日简报",
		Summary:     "次日简报",
		GeneratedAt: day2,
	}
	if err := svc.SaveInsightDailyBrief("default", "ou_user_a", "pm", ansDay2, day2); err != nil {
		t.Fatal(err)
	}
	oldDayDir := filepath.Join(svc.rootDataDir(), "insight-daily-cache", "2026-11-24")
	if _, err := os.Stat(oldDayDir); !os.IsNotExist(err) {
		t.Fatalf("expected previous day cache dir to be pruned, stat err=%v", err)
	}
}

func TestInsightTemplateLifecycleIsolationAndScope(t *testing.T) {
	svc := newTestInsightService(t)
	ownerA := "ou_owner_a"
	userB := "ou_user_b"
	admin := &model.WorkbenchUser{OpenID: "ou_sys_admin", Name: "Admin", Role: model.RoleAdmin}

	tpl, err := svc.SaveInsightTemplateDraft("proj_1", "项目一", ownerA, "张三", "", "问题红黄灯", "说明", "做个看板", "<html>v1</html>")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.ReviewStatus != model.InsightTemplateStatusPrivate {
		t.Fatalf("unexpected initial status: %s", tpl.ReviewStatus)
	}

	// Non-owner cannot view or fetch private template.
	if vis, err := svc.ListVisibleInsightTemplates("proj_1", userB); err != nil || len(vis) != 0 {
		t.Fatalf("private template leaked to user B: %+v err=%v", vis, err)
	}
	if _, _, err := svc.GetInsightTemplateForViewer("proj_1", userB, false, tpl.ID, "run"); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist for non-owner private template, got %v", err)
	}

	// Submit for project-only scope; non-admin cannot approve.
	tpl, err = svc.SubmitInsightTemplateForReview("proj_1", ownerA, tpl.ID, model.InsightTemplateScopeProject)
	if err != nil || tpl.ReviewStatus != model.InsightTemplateStatusPending {
		t.Fatalf("submit failed: %+v err=%v", tpl, err)
	}
	if _, err := svc.ReviewInsightTemplate(&model.WorkbenchUser{OpenID: userB, Role: model.RoleMember}, tpl.ID, "approve", "", ""); err == nil {
		t.Fatal("non-admin should not be able to review template")
	}

	// While owner modifies DraftCode after submission, snapshot SubmittedCode remains v1.
	if _, err := svc.SaveInsightTemplateDraft("proj_1", "项目一", ownerA, "张三", tpl.ID, "问题红黄灯", "说明", "改版", "<html>v2-draft</html>"); err != nil {
		t.Fatal(err)
	}
	tpl, err = svc.ReviewInsightTemplate(admin, tpl.ID, "approve", model.InsightTemplateScopeProject, "ok")
	if err != nil || tpl.PublishedCode != "<html>v1</html>" {
		t.Fatalf("expected approved PublishedCode=v1, got %+v err=%v", tpl, err)
	}

	// User B in proj_1 sees v1 published code (while owner sees v2-draft in run mode).
	gotB, codeB, err := svc.GetInsightTemplateForViewer("proj_1", userB, false, tpl.ID, "run")
	if err != nil || codeB != "<html>v1</html>" || gotB.DraftCode != "" {
		t.Fatalf("user B unexpected template view: code=%q draft=%q err=%v", codeB, gotB.DraftCode, err)
	}
	_, codeA, err := svc.GetInsightTemplateForViewer("proj_1", ownerA, false, tpl.ID, "run")
	if err != nil || codeA != "<html>v2-draft</html>" {
		t.Fatalf("owner expected v2-draft, got %q err=%v", codeA, err)
	}

	// User B in proj_2 CANNOT see project-scoped template until promoted to global.
	if _, _, err := svc.GetInsightTemplateForViewer("proj_2", userB, false, tpl.ID, "run"); !os.IsNotExist(err) {
		t.Fatalf("project-scoped template should not be visible in proj_2: %v", err)
	}
	if _, err := svc.SubmitInsightTemplateForReview("proj_1", ownerA, tpl.ID, model.InsightTemplateScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReviewInsightTemplate(admin, tpl.ID, "approve", model.InsightTemplateScopeGlobal, "global"); err != nil {
		t.Fatal(err)
	}
	_, codeBProj2, err := svc.GetInsightTemplateForViewer("proj_2", userB, false, tpl.ID, "run")
	if err != nil || codeBProj2 != "<html>v2-draft</html>" {
		t.Fatalf("global template failed in proj_2: code=%q err=%v", codeBProj2, err)
	}
}
