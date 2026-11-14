package model

import (
	"errors"
	"strings"
)

const (
	ServerAuthPassword   = "password"
	ServerAuthSSHKey     = "ssh_key"
	MaxServerCredentials = 20
)

var ErrServerCredentials = errors.New("SSH 登录凭据无效")

// ServerCredential is one login method for the configured development host.
type ServerCredential struct {
	ID       string `yaml:"id" json:"id"`
	Name     string `yaml:"name" json:"name"`
	Type     string `yaml:"type" json:"type"`
	Username string `yaml:"username" json:"username"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
	SSHKey   string `yaml:"ssh_key,omitempty" json:"ssh_key,omitempty"`
}

// CredentialEntries exposes legacy credentials as individually editable rows.
// A non-nil empty list means the user explicitly removed all credentials.
func (s ServerProfile) CredentialEntries() []ServerCredential {
	if s.Credentials != nil {
		return s.Credentials
	}
	var entries []ServerCredential
	if s.Password != "" || (s.Username != "" && s.SSHKey == "") {
		entries = append(entries, ServerCredential{
			ID: "legacy-password", Type: ServerAuthPassword, Username: s.Username, Password: s.Password,
		})
	}
	if s.SSHKey != "" {
		entries = append(entries, ServerCredential{
			ID: "legacy-key", Type: ServerAuthSSHKey, Username: s.Username, SSHKey: s.SSHKey,
		})
	}
	return entries
}

func ValidateServerCredentials(entries []ServerCredential) error {
	if len(entries) > MaxServerCredentials {
		return ErrServerCredentials
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Type != ServerAuthPassword && entry.Type != ServerAuthSSHKey {
			return ErrServerCredentials
		}
		if id := strings.TrimSpace(entry.ID); id != "" {
			if seen[id] {
				return ErrServerCredentials
			}
			seen[id] = true
		}
	}
	return nil
}
