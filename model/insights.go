package model

import "time"

// InsightEvidence is a server-verified reference to a project-local data source.
// Do not put tokens, raw API URLs, message bodies or credentials in these fields.
type InsightEvidence struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	ListID   string `json:"list_id,omitempty"`
	RecordID string `json:"record_id,omitempty"`
	ConvID   string `json:"conversation_id,omitempty"`
}

type InsightCard struct {
	Kind        string    `json:"kind"` // metric | bar | line | list | note
	Title       string    `json:"title"`
	Text        string    `json:"text,omitempty"`
	Value       string    `json:"value,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	Values      []float64 `json:"values,omitempty"`
	Items       []string  `json:"items,omitempty"`
	EvidenceIDs []string  `json:"evidence_ids,omitempty"`
}

type InsightAction struct {
	Tag         string   `json:"tag,omitempty"`
	Tone        string   `json:"tone,omitempty"`
	Title       string   `json:"title"`
	Desc        string   `json:"desc,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
}

type InsightAnswer struct {
	Title       string            `json:"title"`
	Summary     string            `json:"summary"`
	HealthScore int               `json:"health_score,omitempty"`
	HealthLevel string            `json:"health_level,omitempty"`
	Headline    string            `json:"headline,omitempty"`
	Actions     []InsightAction   `json:"actions,omitempty"`
	Cards       []InsightCard     `json:"cards"`
	FollowUps   []string          `json:"follow_ups,omitempty"`
	Evidence    []InsightEvidence `json:"evidence,omitempty"`
	GeneratedAt time.Time         `json:"generated_at"`
	Unverified  bool              `json:"unverified,omitempty"`
}

type InsightMessage struct {
	Role   string         `json:"role"`
	Text   string         `json:"text"`
	Answer *InsightAnswer `json:"answer,omitempty"`
	At     time.Time      `json:"at"`
}

// InsightSession is private to the authenticated user and one project.
// No raw tool outputs or source documents are persisted.
type InsightSession struct {
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
	Messages  []InsightMessage `json:"messages"`
}
