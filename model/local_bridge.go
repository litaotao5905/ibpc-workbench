package model

import "time"

type LocalBridgeDevice struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SecretHash string    `json:"secret_hash"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at,omitempty"`
}

type LocalBridgeRequest struct {
	Op      string `json:"op"`
	Project string `json:"project_id"`
	Root    string `json:"root_id"`
	Path    string `json:"rel_path"`
	Offset  int64  `json:"offset"`
	Limit   int    `json:"limit"`
}
