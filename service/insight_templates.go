package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/model"
)

const (
	insightTemplateMaxCodeBytes = 160 * 1024
	insightTemplateMaxPerOwner  = 50
)

var (
	insightTemplateMu        sync.Mutex
	insightTemplateIDPattern = regexp.MustCompile(`^tpl_[a-f0-9]{24}$`)
)

func (s *WorkbenchService) insightTemplatesDir() string {
	return filepath.Join(s.rootDataDir(), "insight-templates", "items")
}

func (s *WorkbenchService) insightTemplatePath(id string) (string, error) {
	if !insightTemplateIDPattern.MatchString(id) {
		return "", os.ErrNotExist
	}
	return filepath.Join(s.insightTemplatesDir(), id+".json"), nil
}

func newInsightTemplateID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "tpl_" + hex.EncodeToString(b[:]), nil
}

func readAllInsightTemplatesLocked(dir string) ([]*model.InsightTemplate, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]*model.InsightTemplate, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !insightTemplateIDPattern.MatchString(id) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var tpl model.InsightTemplate
		if err := json.Unmarshal(b, &tpl); err != nil || tpl.ID == "" {
			continue
		}
		tpl.ProjectID = normalizeInsightProjectID(tpl.ProjectID)
		out = append(out, &tpl)
	}
	return out, nil
}

func readInsightTemplateLocked(path string) (*model.InsightTemplate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tpl model.InsightTemplate
	if err := json.Unmarshal(b, &tpl); err != nil {
		return nil, err
	}
	tpl.ProjectID = normalizeInsightProjectID(tpl.ProjectID)
	return &tpl, nil
}

func summarizeInsightTemplate(tpl *model.InsightTemplate, viewerOpenID string) model.InsightTemplateSummary {
	return model.InsightTemplateSummary{
		ID:             tpl.ID,
		ProjectID:      tpl.ProjectID,
		ProjectName:    tpl.ProjectName,
		OwnerOpenID:    tpl.OwnerOpenID,
		OwnerName:      tpl.OwnerName,
		Name:           tpl.Name,
		Description:    tpl.Description,
		Prompt:         tpl.Prompt,
		IsOwner:        viewerOpenID != "" && tpl.OwnerOpenID == viewerOpenID,
		HasPublished:   tpl.PublishedCode != "",
		PublishedScope: tpl.PublishedScope,
		SubmittedScope: tpl.SubmittedScope,
		ReviewStatus:   tpl.ReviewStatus,
		ReviewNote:     tpl.ReviewNote,
		UpdatedAt:      tpl.UpdatedAt,
		SubmittedAt:    tpl.SubmittedAt,
		PublishedAt:    tpl.PublishedAt,
	}
}

func templatePublishedVisible(tpl *model.InsightTemplate, projectID string) bool {
	if tpl == nil || tpl.PublishedCode == "" {
		return false
	}
	if tpl.PublishedScope == model.InsightTemplateScopeGlobal {
		return true
	}
	return tpl.PublishedScope == model.InsightTemplateScopeProject &&
		normalizeInsightProjectID(tpl.ProjectID) == normalizeInsightProjectID(projectID)
}

func validInsightTemplateScope(scope string) bool {
	return scope == model.InsightTemplateScopeProject || scope == model.InsightTemplateScopeGlobal
}

// ListVisibleInsightTemplates returns owner drafts (scoped to projectID) plus published
// templates visible to the current project. Never includes raw code.
func (s *WorkbenchService) ListVisibleInsightTemplates(projectID, viewerOpenID string) ([]model.InsightTemplateSummary, error) {
	projectID = normalizeInsightProjectID(projectID)

	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	all, err := readAllInsightTemplatesLocked(s.insightTemplatesDir())
	if err != nil {
		return nil, err
	}
	out := make([]model.InsightTemplateSummary, 0)
	for _, tpl := range all {
		isOwner := viewerOpenID != "" && tpl.OwnerOpenID == viewerOpenID && tpl.ProjectID == projectID
		pubVisible := templatePublishedVisible(tpl, projectID)
		if !isOwner && !pubVisible {
			continue
		}
		summary := summarizeInsightTemplate(tpl, viewerOpenID)
		summary.IsOwner = isOwner
		if !isOwner {
			// Do not expose author's private draft prompt/review notes on shared entries.
			summary.Prompt = ""
			summary.ReviewNote = ""
		}
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsOwner != out[j].IsOwner {
			return out[i].IsOwner
		}
		if out[i].IsOwner {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if !out[i].PublishedAt.Equal(out[j].PublishedAt) {
			return out[i].PublishedAt.After(out[j].PublishedAt)
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// CountPendingInsightTemplates returns the number of templates awaiting system admin review.
func (s *WorkbenchService) CountPendingInsightTemplates() int {
	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	all, err := readAllInsightTemplatesLocked(s.insightTemplatesDir())
	if err != nil {
		return 0
	}
	count := 0
	for _, tpl := range all {
		if tpl.ReviewStatus == model.InsightTemplateStatusPending {
			count++
		}
	}
	return count
}

// GetInsightTemplateForViewer retrieves sanitized template metadata and the active code
// permitted for the given viewer and execution mode ("run", "draft", or "review").
func (s *WorkbenchService) GetInsightTemplateForViewer(projectID, viewerOpenID string, isSystemAdmin bool, id, mode string) (*model.InsightTemplate, string, error) {
	projectID = normalizeInsightProjectID(projectID)
	path, err := s.insightTemplatePath(id)
	if err != nil {
		return nil, "", err
	}

	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	tpl, err := readInsightTemplateLocked(path)
	if err != nil {
		return nil, "", err
	}
	isOwner := viewerOpenID != "" && tpl.OwnerOpenID == viewerOpenID && tpl.ProjectID == projectID
	pubVisible := templatePublishedVisible(tpl, projectID)

	var activeCode string
	sanitized := *tpl
	sanitized.DraftCode = ""
	sanitized.SubmittedCode = ""
	sanitized.PublishedCode = ""

	switch mode {
	case "draft":
		if !isOwner {
			return nil, "", os.ErrNotExist
		}
		activeCode = tpl.DraftCode
		if activeCode == "" {
			activeCode = tpl.PublishedCode
		}
	case "review":
		if !isSystemAdmin || (tpl.ReviewStatus != model.InsightTemplateStatusPending && tpl.PublishedCode == "") {
			return nil, "", os.ErrNotExist
		}
		if tpl.ReviewStatus == model.InsightTemplateStatusPending && tpl.SubmittedCode != "" {
			activeCode = tpl.SubmittedCode
		} else {
			activeCode = tpl.PublishedCode
		}
	case "", "run":
		if isOwner {
			activeCode = tpl.DraftCode
			if activeCode == "" {
				activeCode = tpl.PublishedCode
			}
		} else if pubVisible {
			activeCode = tpl.PublishedCode
			sanitized.Prompt = ""
			sanitized.ReviewNote = ""
		} else {
			return nil, "", os.ErrNotExist
		}
	default:
		return nil, "", fmt.Errorf("无效的模板查看模式")
	}
	if !isOwner && !isSystemAdmin {
		sanitized.Prompt = ""
		sanitized.ReviewNote = ""
	}
	return &sanitized, activeCode, nil
}

// SaveInsightTemplateDraft creates or updates the owner's private template draft.
// Published snapshots are never modified by draft edits.
func (s *WorkbenchService) SaveInsightTemplateDraft(projectID, projectName, ownerOpenID, ownerName, id, name, desc, prompt, code string) (*model.InsightTemplate, error) {
	projectID = normalizeInsightProjectID(projectID)
	name = InsightTrimRunes(strings.TrimSpace(name), 60)
	desc = InsightTrimRunes(strings.TrimSpace(desc), 240)
	prompt = InsightTrimRunes(strings.TrimSpace(prompt), 2000)
	code = strings.TrimSpace(code)

	if ownerOpenID == "" {
		return nil, ErrNoActor
	}
	if name == "" {
		return nil, fmt.Errorf("请填写模板名称")
	}
	if code == "" {
		return nil, fmt.Errorf("模板代码不能为空")
	}
	if len(code) > insightTemplateMaxCodeBytes {
		return nil, fmt.Errorf("模板代码体积不能超过 %dKB", insightTemplateMaxCodeBytes/1024)
	}

	now := time.Now()
	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	dir := s.insightTemplatesDir()
	var tpl *model.InsightTemplate
	var path string

	if id == "" {
		existing, err := readAllInsightTemplatesLocked(dir)
		if err != nil {
			return nil, err
		}
		owned := 0
		for _, item := range existing {
			if item.OwnerOpenID == ownerOpenID {
				owned++
			}
		}
		if owned >= insightTemplateMaxPerOwner {
			return nil, fmt.Errorf("个人模板数量已达上限（最多 %d 个）", insightTemplateMaxPerOwner)
		}
		newID, err := newInsightTemplateID()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, newID+".json")
		tpl = &model.InsightTemplate{
			ID:           newID,
			ProjectID:    projectID,
			ProjectName:  InsightTrimRunes(strings.TrimSpace(projectName), 80),
			OwnerOpenID:  ownerOpenID,
			OwnerName:    InsightTrimRunes(strings.TrimSpace(ownerName), 60),
			Name:         name,
			Description:  desc,
			Prompt:       prompt,
			DraftCode:    code,
			ReviewStatus: model.InsightTemplateStatusPrivate,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
	} else {
		var err error
		path, err = s.insightTemplatePath(id)
		if err != nil {
			return nil, err
		}
		tpl, err = readInsightTemplateLocked(path)
		if err != nil {
			return nil, err
		}
		if tpl.OwnerOpenID != ownerOpenID || tpl.ProjectID != projectID {
			return nil, os.ErrNotExist
		}
		tpl.Name = name
		tpl.Description = desc
		tpl.Prompt = prompt
		tpl.DraftCode = code
		tpl.UpdatedAt = now
		if ownerName != "" {
			tpl.OwnerName = InsightTrimRunes(strings.TrimSpace(ownerName), 60)
		}
		if projectName != "" {
			tpl.ProjectName = InsightTrimRunes(strings.TrimSpace(projectName), 80)
		}
	}

	if err := writeInsightJSONAtomic(path, tpl); err != nil {
		return nil, err
	}
	cp := *tpl
	return &cp, nil
}

// DeleteInsightTemplate removes a private template (or any template when deleted by a system admin).
func (s *WorkbenchService) DeleteInsightTemplate(projectID, actorOpenID string, isSystemAdmin bool, id string) error {
	projectID = normalizeInsightProjectID(projectID)
	path, err := s.insightTemplatePath(id)
	if err != nil {
		return err
	}

	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	tpl, err := readInsightTemplateLocked(path)
	if err != nil {
		return err
	}
	isOwner := actorOpenID != "" && tpl.OwnerOpenID == actorOpenID && tpl.ProjectID == projectID
	if !isOwner && !isSystemAdmin {
		return os.ErrNotExist
	}
	if tpl.PublishedCode != "" && !isSystemAdmin {
		return fmt.Errorf("该模板已上架共享，请联系系统管理员先下架后再删除")
	}
	return os.Remove(path)
}

// SubmitInsightTemplateForReview freezes the owner's current DraftCode as a pending
// submission snapshot for the requested sharing scope ("project" or "global").
func (s *WorkbenchService) SubmitInsightTemplateForReview(projectID, ownerOpenID, id, scope string) (*model.InsightTemplate, error) {
	projectID = normalizeInsightProjectID(projectID)
	if !validInsightTemplateScope(scope) {
		return nil, fmt.Errorf("请选择有效的发布范围（当前项目或全局所有项目）")
	}
	path, err := s.insightTemplatePath(id)
	if err != nil {
		return nil, err
	}

	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	tpl, err := readInsightTemplateLocked(path)
	if err != nil {
		return nil, err
	}
	if tpl.OwnerOpenID != ownerOpenID || tpl.ProjectID != projectID {
		return nil, os.ErrNotExist
	}
	if strings.TrimSpace(tpl.DraftCode) == "" {
		return nil, fmt.Errorf("当前草稿代码为空，无法提交审核")
	}
	now := time.Now()
	tpl.SubmittedCode = tpl.DraftCode
	tpl.SubmittedScope = scope
	tpl.SubmittedAt = now
	tpl.ReviewStatus = model.InsightTemplateStatusPending
	tpl.ReviewNote = ""
	tpl.UpdatedAt = now
	if err := writeInsightJSONAtomic(path, tpl); err != nil {
		return nil, err
	}
	cp := *tpl
	return &cp, nil
}

// ListInsightTemplatesForAdminReview lists all pending submissions and currently published templates.
func (s *WorkbenchService) ListInsightTemplatesForAdminReview() ([]model.InsightTemplateSummary, error) {
	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	all, err := readAllInsightTemplatesLocked(s.insightTemplatesDir())
	if err != nil {
		return nil, err
	}
	out := make([]model.InsightTemplateSummary, 0)
	for _, tpl := range all {
		if tpl.ReviewStatus != model.InsightTemplateStatusPending && tpl.PublishedCode == "" {
			continue
		}
		out = append(out, summarizeInsightTemplate(tpl, ""))
	}
	sort.Slice(out, func(i, j int) bool {
		pi := out[i].ReviewStatus == model.InsightTemplateStatusPending
		pj := out[j].ReviewStatus == model.InsightTemplateStatusPending
		if pi != pj {
			return pi
		}
		if pi {
			return out[i].SubmittedAt.After(out[j].SubmittedAt)
		}
		return out[i].PublishedAt.After(out[j].PublishedAt)
	})
	return out, nil
}

// ReviewInsightTemplate lets a system administrator approve, reject, or unpublish a template.
func (s *WorkbenchService) ReviewInsightTemplate(admin *model.WorkbenchUser, id, action, scope, note string) (*model.InsightTemplate, error) {
	if admin == nil || admin.Role != model.RoleAdmin {
		return nil, fmt.Errorf("需要系统管理员权限")
	}
	path, err := s.insightTemplatePath(id)
	if err != nil {
		return nil, err
	}

	insightTemplateMu.Lock()
	defer insightTemplateMu.Unlock()

	tpl, err := readInsightTemplateLocked(path)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cleanNote := InsightTrimRunes(strings.TrimSpace(note), 200)
	reviewer := InsightTrimRunes(strings.TrimSpace(admin.Name), 60)
	if reviewer == "" {
		reviewer = admin.OpenID
	}

	switch action {
	case "approve":
		if tpl.ReviewStatus != model.InsightTemplateStatusPending || strings.TrimSpace(tpl.SubmittedCode) == "" {
			return nil, fmt.Errorf("当前模板不处于待审核状态")
		}
		finalScope := scope
		if finalScope == "" {
			finalScope = tpl.SubmittedScope
		}
		if !validInsightTemplateScope(finalScope) {
			return nil, fmt.Errorf("发布范围无效")
		}
		tpl.PublishedCode = tpl.SubmittedCode
		tpl.PublishedScope = finalScope
		tpl.PublishedAt = now
		tpl.ReviewStatus = model.InsightTemplateStatusApproved
		tpl.ReviewedBy = reviewer
		tpl.ReviewNote = cleanNote
		tpl.UpdatedAt = now
	case "reject":
		if tpl.ReviewStatus != model.InsightTemplateStatusPending {
			return nil, fmt.Errorf("当前模板不处于待审核状态")
		}
		tpl.ReviewStatus = model.InsightTemplateStatusRejected
		tpl.ReviewedBy = reviewer
		tpl.ReviewNote = cleanNote
		tpl.UpdatedAt = now
	case "unpublish":
		tpl.PublishedCode = ""
		tpl.PublishedScope = ""
		tpl.PublishedAt = time.Time{}
		tpl.ReviewStatus = model.InsightTemplateStatusPrivate
		tpl.ReviewedBy = reviewer
		tpl.ReviewNote = cleanNote
		tpl.UpdatedAt = now
	default:
		return nil, fmt.Errorf("无效的审核操作")
	}

	if err := writeInsightJSONAtomic(path, tpl); err != nil {
		return nil, err
	}
	cp := *tpl
	return &cp, nil
}
