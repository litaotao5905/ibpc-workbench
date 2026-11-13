package model

import (
	"encoding/json"
	"time"
)

// ConfigChange 配置中心的一次配置变更记录（问题49）。请求体与改前内容中的敏感字段已打码，不存明文。
type ConfigChange struct {
	ID         string          `json:"id"`
	ItemID     string          `json:"item_id"`
	ItemName   string          `json:"item_name"`
	ProjectID  string          `json:"project_id,omitempty"`
	Action     string          `json:"action"` // create / update / delete
	TargetKey  string          `json:"target_key,omitempty"`
	Summary    string          `json:"summary"`
	Diff       []ConfigDiff    `json:"diff,omitempty"`
	Before     json.RawMessage `json:"before,omitempty"` // 改前完整内容（已打码），撤销时据此生成反向提议
	Method     string          `json:"method"`
	Path       string          `json:"path"`
	ViaAI      bool            `json:"via_ai"`
	ActorID    string          `json:"actor_id"`
	ActorName  string          `json:"actor_name"`
	CreatedAt  time.Time       `json:"created_at"`
	RevertOf   string          `json:"revert_of,omitempty"`
	RevertedBy string          `json:"reverted_by,omitempty"`
}

// ConfigDiff 一个字段的改前 / 改后（展示用，敏感字段为掩码）
type ConfigDiff struct {
	Path   string `json:"path"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}
