package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

type MemoryFeature string

const (
	MemoryManageFeature  MemoryFeature = "project_memory"
	MemoryInsightFeature MemoryFeature = "ai_insights"
	MemoryConfigFeature  MemoryFeature = "config_center"
)

type MemorySourceKind string

const (
	MemoryList         MemorySourceKind = "list"
	MemoryDocx         MemorySourceKind = "docx"
	MemoryWiki         MemorySourceKind = "wiki"
	MemoryBackground   MemorySourceKind = "project_background"
	MemoryConversation MemorySourceKind = "conversation"
)

type MemorySourceRef struct {
	Kind     MemorySourceKind `json:"kind"`
	SourceID string           `json:"source_id"`
	RecordID string           `json:"record_id,omitempty"`
}

type MemoryDependency struct {
	MemorySourceRef
	Version string `json:"version"`
}

type MemoryEvidence struct {
	ProjectID string `json:"-"`
	MemoryDependency
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
}

// MemoryContentScreen must affirmatively classify the exact text as safe to
// retain or reuse. Unknown classifications and errors must deny.
type MemoryContentScreen func(ctx context.Context, projectID, openID, text string) (bool, error)

var (
	ErrMemoryOAuth       = errors.New("飞书个人授权无效，请重新授权")
	ErrMemoryDenied      = errors.New("没有记忆功能访问权限")
	ErrMemoryMissing     = errors.New("记忆不存在或不可访问")
	ErrMemoryConflict    = errors.New("记忆版本已变更或状态不允许此操作")
	ErrMemoryInvalid     = errors.New("记忆参数无效")
	ErrMemorySensitive   = errors.New("内容包含敏感信息或无法确认内容安全")
	ErrMemoryUnverified  = errors.New("无法核实来源权限或版本")
	ErrMemoryUnavailable = errors.New("授权知识网关或内容分类策略尚未接入")
	ErrMemoryCapacity    = errors.New("项目记忆已达到存储上限")
)

const (
	memoryMaxText         = 32000
	memoryMaxDependencies = 12
	memoryMaxItems        = 2000
	memoryAuditLimit      = 500
)

var memoryIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,160}$`)

// Reject recognized credentials and personal identifiers even if a configured
// classifier approves them. The classifier covers information the patterns miss.
var memorySensitive = regexp.MustCompile(`(?i)` +
	`-----BEGIN [A-Z ]*PRIVATE KEY-----|` +
	`(?:gh[pousr]_\w{12,}|github_pat_\w{12,}|sk-[\w-]{16,}|(?:AKIA|ASIA)[A-Z0-9]{16}|xox[baprs]-[\w-]{12,})|` +
	`\b(?:bearer|basic)\s+[\w./+=-]{8,}|[\w.+-]+@[\w.-]+\.[a-z]{2,}|` +
	`[0-9]{17}[0-9x]|(?:^|[^0-9])(?:\+?86[- ]?)?1[3-9][0-9]{9}(?:$|[^0-9])|` +
	`(?:password|passwd|secret|credential|api[_ -]?key|(?:access|refresh)[_ -]?token|authorization|身份证|护照|银行卡|手机号|手机号码|个人住址|家庭住址|病历|薪资明细|密码|口令|私钥|访问令牌|凭据|【私密】)`)

func validMemoryRef(ref MemorySourceRef) bool {
	if !memoryIDPattern.MatchString(ref.SourceID) {
		return false
	}
	switch ref.Kind {
	case MemoryList, MemoryConversation:
		return memoryIDPattern.MatchString(ref.RecordID)
	case MemoryDocx, MemoryWiki, MemoryBackground:
		return ref.RecordID == ""
	default:
		return false
	}
}

func safeMemoryID(id string) bool {
	return memoryIDPattern.MatchString(id) && id != "." && id != ".."
}

func (s *MemoryService) contentSafe(ctx context.Context, who Actor, text string) bool {
	if ctx.Err() != nil || s.screen == nil || len(text) > memoryMaxText || !utf8.ValidString(text) ||
		strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) || memorySensitive.MatchString(text) {
		return false
	}
	ok, err := s.screen(ctx, s.projectID, who.OpenID, text)
	return ok && err == nil && ctx.Err() == nil
}

func (s *MemoryService) authorize(who Actor, feature MemoryFeature, manage bool) error {
	if strings.TrimSpace(who.OpenID) == "" {
		return ErrMemoryDenied
	}
	if !s.projectGate(who.OpenID, feature, manage) {
		return ErrMemoryDenied
	}
	return nil
}

func memoryProjectGate(p *model.Project, u *model.WorkbenchUser, feature MemoryFeature, manage bool) bool {
	if !CanAccessProject(p, u) {
		return false
	}
	if manage {
		return CanManageProject(p, u)
	}
	switch feature {
	case MemoryManageFeature, MemoryConfigFeature:
		return true
	case MemoryInsightFeature:
		if CanManageProject(p, u) {
			return true
		}
		for _, id := range p.InsightMemberIDs {
			if id == u.OpenID {
				return true
			}
		}
	}
	return false
}

type MemoryKind string

const (
	MemoryResolution         MemoryKind = "resolution"
	MemoryDecision           MemoryKind = "decision"
	MemoryAcceptance         MemoryKind = "acceptance"
	MemoryStandard           MemoryKind = "standard"
	MemoryArchitecture       MemoryKind = "architecture"
	MemoryRule               MemoryKind = "rule"
	MemoryLesson             MemoryKind = "lesson"
	MemoryTerminology        MemoryKind = "terminology"
	MemoryCommonField        MemoryKind = "common_field"
	MemoryDraft              MemoryKind = "draft"
	MemoryPreference         MemoryKind = "preference"
	MemoryHabit              MemoryKind = "habit"
	MemoryOutputFormat       MemoryKind = "output_format"
	MemoryPersonalBackground MemoryKind = "background"
)

type MemoryStatus string

const (
	MemoryCandidate   MemoryStatus = "candidate"
	MemoryTrusted     MemoryStatus = "trusted"
	MemoryWithdrawn   MemoryStatus = "withdrawn"
	MemoryReturned    MemoryStatus = "returned"
	MemoryNeedsReview MemoryStatus = "needs_review"
	MemoryInvalid     MemoryStatus = "invalid"
)

type ProjectMemory struct {
	ID             string             `json:"id"`
	Version        uint64             `json:"version"`
	Kind           MemoryKind         `json:"kind"`
	Status         MemoryStatus       `json:"status"`
	Text           string             `json:"text"`
	Dependencies   []MemoryDependency `json:"dependencies"`
	ProposedBy     string             `json:"proposed_by"`
	ReviewedBy     string             `json:"reviewed_by,omitempty"`
	UpdatedAt      time.Time          `json:"updated_at"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	Trigger        string             `json:"trigger,omitempty"`
}

type MemoryProposal struct {
	Kind           MemoryKind        `json:"kind"`
	Text           string            `json:"text"`
	Sources        []MemorySourceRef `json:"sources"`
	Version        uint64            `json:"version,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Trigger        string            `json:"trigger,omitempty"`
}

type MemoryCandidateRequest struct {
	Trigger        string            `json:"trigger"`
	Kind           MemoryKind        `json:"kind"`
	Text           string            `json:"text"`
	Sources        []MemorySourceRef `json:"sources"`
	IdempotencyKey string            `json:"idempotency_key"`
}

type MemoryCandidateResult struct {
	ProjectMemory
	Deduplicated bool `json:"deduplicated"`
}

type PersonalMemoryPolicy struct {
	AutoSuggest   bool         `json:"auto_suggest"`
	AutoSaveKinds []MemoryKind `json:"auto_save_kinds"`
}

type PersonalMemory struct {
	ID        string     `json:"id"`
	Version   uint64     `json:"version"`
	Kind      MemoryKind `json:"kind"`
	Text      string     `json:"text"`
	Disabled  bool       `json:"disabled"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type PersonalMemoryInput struct {
	Kind       MemoryKind `json:"kind"`
	Text       string     `json:"text"`
	Disabled   bool       `json:"disabled"`
	TTLSeconds int64      `json:"ttl_seconds"`
	Version    uint64     `json:"version,omitempty"`
}

type TrustedMemory struct {
	ID           string             `json:"id"`
	Version      uint64             `json:"version"`
	Kind         MemoryKind         `json:"kind"`
	Text         string             `json:"text"`
	Dependencies []MemoryDependency `json:"dependencies"`
}

type MemoryReuseResult struct {
	Knowledge         []MemoryEvidence   `json:"knowledge"`
	Trusted           []TrustedMemory    `json:"trusted"`
	Partial           bool               `json:"partial"`
	KnowledgeCoverage knowledge.Coverage `json:"knowledge_coverage"`
	SourcesUnverified bool               `json:"sources_unverified"`
	Failure           string             `json:"failure,omitempty"`
}

type MemoryTokenUsage struct {
	InputTokens  uint64 `json:"input_tokens"`
	OutputTokens uint64 `json:"output_tokens"`
}

type MemoryAuditEvent struct {
	Time        time.Time         `json:"time"`
	ActorID     string            `json:"actor_id"`
	Feature     MemoryFeature     `json:"feature"`
	Action      string            `json:"action"`
	MemoryID    string            `json:"memory_id,omitempty"`
	Version     uint64            `json:"version,omitempty"`
	ResultCount int               `json:"result_count,omitempty"`
	Partial     bool              `json:"partial,omitempty"`
	Usage       *MemoryTokenUsage `json:"usage,omitempty"`
}

type MemoryAudit struct {
	Events []MemoryAuditEvent                 `json:"events"`
	Tokens map[MemoryFeature]MemoryTokenUsage `json:"tokens"`
}
