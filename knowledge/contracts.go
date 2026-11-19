// Package knowledge defines the project-scoped knowledge search contract.
package knowledge

import (
	"context"
	"errors"
	"time"
)

var (
	ErrAccessDenied = errors.New("knowledge access could not be verified")
	ErrInvalidQuery = errors.New("invalid knowledge search request")
	ErrUnavailable  = errors.New("knowledge index unavailable")
)

type SourceType string

const SourceList SourceType = "list"

type Coverage string

const (
	CoverageComplete Coverage = "complete"
	CoveragePartial  Coverage = "partial"
)

type Source struct {
	ProjectID string     `json:"project_id"`
	OpenID    string     `json:"open_id"`
	SourceID  string     `json:"source_id"`
	Type      SourceType `json:"type"`
}

type Version struct {
	Revision     string    `json:"revision,omitempty"`
	LastModified time.Time `json:"last_modified,omitempty"`
	Digest       string    `json:"digest"`
}

// ACL binds indexed content to the viewer's authorization at indexing time.
// Proof is a non-secret fingerprint. Credentials such as OAuth tokens stay in the source adapter.
type ACL struct {
	Source
	Proof     string    `json:"proof"`
	CheckedAt time.Time `json:"checked_at"`
}

type Evidence struct {
	Source
	RecordID string  `json:"record_id"`
	URL      string  `json:"url"`
	Version  Version `json:"version"`
}

type Chunk struct {
	Evidence
	Fields  map[string]string `json:"fields"`
	Invalid bool              `json:"invalid"`
}

type SyncState struct {
	Source
	Version  Version   `json:"version"`
	Coverage Coverage  `json:"coverage"`
	Invalid  bool      `json:"invalid"`
	SyncedAt time.Time `json:"synced_at"`
}

// Scope selects the calling feature and optionally narrows the authorized sources.
type Scope struct {
	Feature       string
	SourceIDs     []string
	SourceTypes   []SourceType
	FirstPageOnly bool // Opt-in limit of 200 live records per list.
}

type Query struct {
	Text   string
	Fields map[string]string // Exact matches by source field name.
	Limit  int               // Zero selects the service default.
}

type Result struct {
	Hits       []Chunk     `json:"hits"`
	Sources    []SyncState `json:"sources"`
	Coverage   Coverage    `json:"coverage"`
	Unverified bool        `json:"sources_unverified,omitempty"` // At least one source failed live verification.
}

// Searcher accepts project and user IDs resolved by the authenticated server.
// Each call verifies project, feature and source access before returning evidence.
type Searcher interface {
	AuthorizedSearch(ctx context.Context, projectID, openID string, scope Scope, query Query) (Result, error)
}
