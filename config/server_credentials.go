package config

import (
	"fmt"
	"slices"
	"strings"

	"ibpc-workbench/model"
)

func maskServerCredentials(entries []model.ServerCredential) []model.ServerCredential {
	out := slices.Clone(entries)
	for i := range out {
		out[i].Password = maskSecret(out[i].Password)
		out[i].SSHKey = maskSecret(out[i].SSHKey)
	}
	return out
}

func mergeServerCredentials(out *model.ServerProfile, old, req model.ServerProfile) {
	if req.Credentials != nil {
		prior := make(map[string]model.ServerCredential)
		for _, entry := range old.CredentialEntries() {
			prior[entry.ID] = entry
		}
		entries := slices.Clone(req.Credentials)
		used := make(map[string]bool, len(entries))
		for i := range entries {
			entry := &entries[i]
			entry.ID = strings.TrimSpace(entry.ID)
			entry.Name = strings.TrimSpace(entry.Name)
			entry.Username = strings.TrimSpace(entry.Username)
			used[entry.ID] = true
			before := prior[entry.ID]
			switch entry.Type {
			case model.ServerAuthPassword:
				entry.SSHKey = ""
				if isUnchangedSecret(entry.Password) {
					entry.Password = before.Password
				}
			case model.ServerAuthSSHKey:
				entry.Password = ""
				if isUnchangedSecret(entry.SSHKey) {
					entry.SSHKey = before.SSHKey
				}
			}
		}
		next := 1
		for i := range entries {
			if entries[i].ID != "" {
				continue
			}
			for {
				id := fmt.Sprintf("ssh-%d", next)
				next++
				if _, existed := prior[id]; !existed && !used[id] {
					entries[i].ID = id
					break
				}
			}
		}
		out.Credentials = entries
		syncLegacyServerCredential(out)
		return
	}

	if old.Credentials == nil {
		setIfNonEmpty(&out.Username, req.Username)
		if !isUnchangedSecret(req.Password) {
			out.Password = req.Password
		}
		if !isUnchangedSecret(req.SSHKey) {
			out.SSHKey = req.SSHKey
		}
		return
	}
	out.Credentials = slices.Clone(old.Credentials)
	username := strings.TrimSpace(req.Username)
	passwordChanged := !isUnchangedSecret(req.Password)
	keyChanged := !isUnchangedSecret(req.SSHKey)
	if !passwordChanged && !keyChanged {
		if username != "" && len(out.Credentials) > 0 {
			out.Credentials[0].Username = username
		} else if username != "" {
			out.Credentials = append(out.Credentials, model.ServerCredential{ID: "ssh-1", Type: model.ServerAuthPassword, Username: username})
		}
	} else {
		if passwordChanged {
			mergeLegacyCredential(out, username, model.ServerAuthPassword, req.Password)
		}
		if keyChanged {
			mergeLegacyCredential(out, username, model.ServerAuthSSHKey, req.SSHKey)
		}
	}
	syncLegacyServerCredential(out)
}

func mergeLegacyCredential(out *model.ServerProfile, username, kind, value string) {
	if username == "" {
		username = out.Username
	}
	for i := range out.Credentials {
		entry := &out.Credentials[i]
		if entry.Type == kind && entry.Username == username {
			if kind == model.ServerAuthPassword {
				entry.Password = value
			} else {
				entry.SSHKey = value
			}
			return
		}
	}
	if len(out.Credentials) >= model.MaxServerCredentials {
		return
	}
	used := make(map[string]bool, len(out.Credentials))
	for _, entry := range out.Credentials {
		used[entry.ID] = true
	}
	var id string
	for n := 1; ; n++ {
		id = fmt.Sprintf("ssh-%d", n)
		if !used[id] {
			break
		}
	}
	entry := model.ServerCredential{ID: id, Username: username, Type: kind}
	if kind == model.ServerAuthPassword {
		entry.Password = value
	} else {
		entry.SSHKey = value
	}
	out.Credentials = append(out.Credentials, entry)
}

func syncLegacyServerCredential(server *model.ServerProfile) {
	server.Username, server.Password, server.SSHKey = "", "", ""
	if len(server.Credentials) > 0 {
		first := server.Credentials[0]
		server.Username, server.Password, server.SSHKey = first.Username, first.Password, first.SSHKey
	}
}
