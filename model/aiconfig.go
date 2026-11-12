package model

import "time"

// AIConfig 管理员配置的通用 AI 能力（OpenAI 兼容接口）。APIKey 只存服务端，任何接口都不回传明文。
type AIConfig struct {
	BaseURL        string    `json:"base_url"`
	APIKey         string    `json:"api_key"`
	Model          string    `json:"model"`
	Temperature    *float64  `json:"temperature,omitempty"`
	TimeoutSeconds int       `json:"timeout_seconds,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
	UpdatedBy      string    `json:"updated_by,omitempty"`
}
