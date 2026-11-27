package model

import "time"

type ProxyConfig struct {
	Enabled   bool      `json:"enabled"`
	Scope     string    `json:"scope"`
	ProxyURL  string    `json:"proxy_url"`
	NoProxy   string    `json:"no_proxy"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}
