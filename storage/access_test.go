package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestSeedAdminAndObsoleteDemotion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workbench_store.json")
	raw := StoreData{
		Users: map[string]*model.WorkbenchUser{
			model.ObsoleteAdminOpenID: {
				OpenID: model.ObsoleteAdminOpenID,
				Name:   "旧账号",
				Role:   model.RoleAdmin,
			},
			model.SeedAdminOpenID: {
				OpenID: model.SeedAdminOpenID,
				Name:   "",
				Role:   model.RoleMember,
			},
		},
		Tasks:         map[string]*model.Task{},
		Conversations: map[string]*model.Conversation{},
		Messages:      map[string][]*model.Message{},
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	seed := st.UserByOpenID(model.SeedAdminOpenID)
	if seed == nil || seed.Role != model.RoleAdmin || seed.Name != model.SeedAdminName {
		t.Fatalf("种子管理员不正确: %+v", seed)
	}
	old := st.UserByOpenID(model.ObsoleteAdminOpenID)
	if old == nil || old.Role != model.RoleMember {
		t.Fatalf("旧 ID 仍被当作管理员: %+v", old)
	}
	if _, err := st.UpsertWorkbenchUser(model.ObsoleteAdminOpenID, "旧账号", model.RoleAdmin); err != model.ErrObsoleteAdmin {
		t.Fatalf("旧 ID 升管理员应拒绝, got %v", err)
	}
	if _, err := st.UpsertWorkbenchUser(model.SeedAdminOpenID, "", model.RoleMember); err != model.ErrSeedProtected {
		t.Fatalf("降级种子管理员应拒绝, got %v", err)
	}
	if err := st.RemoveWorkbenchUser(model.SeedAdminOpenID); err != model.ErrSeedProtected {
		t.Fatalf("移除种子管理员应拒绝, got %v", err)
	}
}

func TestUserAuthIndexedByOpenID(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &model.FeishuUserAuth{OpenID: "ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", AccessToken: "u-a", Name: "甲"}
	b := &model.FeishuUserAuth{OpenID: "ou_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", AccessToken: "u-b", Name: "乙"}
	if err := st.SaveUserAuth(a); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveUserAuth(b); err != nil {
		t.Fatal(err)
	}
	if got := st.GetUserAuthByOpenID(a.OpenID); got == nil || got.AccessToken != "u-a" {
		t.Fatalf("甲的令牌被覆盖: %+v", got)
	}
	if got := st.GetUserAuthByOpenID(b.OpenID); got == nil || got.AccessToken != "u-b" {
		t.Fatalf("乙的令牌丢失: %+v", got)
	}

	// 旧版单槽不再是「最近一次保存授权的人」：普通成员的令牌只进按 open_id 的索引
	if st.GetUserAuth() != nil {
		t.Fatalf("成员的令牌不应写入旧版单槽: %+v", st.GetUserAuth())
	}
	adm := &model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "u-adm", Name: "管理员"}
	if err := st.SaveUserAuth(adm); err != nil {
		t.Fatal(err)
	}
	if got := st.GetUserAuth(); got == nil || got.OpenID != model.SeedAdminOpenID {
		t.Fatalf("种子管理员的令牌应写入单槽: %+v", got)
	}
	// 乙刷新令牌（再次保存）后，单槽仍是管理员，不会被覆盖
	b.AccessToken = "u-b2"
	if err := st.SaveUserAuth(b); err != nil {
		t.Fatal(err)
	}
	if got := st.GetUserAuth(); got == nil || got.OpenID != model.SeedAdminOpenID || got.AccessToken != "u-adm" {
		t.Fatalf("乙保存令牌不应冲掉单槽里的管理员: %+v", got)
	}

	// 只删乙：甲、管理员的令牌和单槽都不受影响
	if err := st.DeleteUserAuth(b.OpenID); err != nil {
		t.Fatal(err)
	}
	if st.GetUserAuthByOpenID(b.OpenID) != nil {
		t.Fatal("乙的令牌应被删除")
	}
	if got := st.GetUserAuthByOpenID(a.OpenID); got == nil || got.AccessToken != "u-a" {
		t.Fatalf("删除乙不应影响甲: %+v", got)
	}
	if got := st.GetUserAuth(); got == nil || got.OpenID != model.SeedAdminOpenID {
		t.Fatalf("删除乙不应清掉管理员的单槽: %+v", got)
	}
	if got := st.GetUserAuthByOpenID(model.SeedAdminOpenID); got == nil {
		t.Fatal("删除乙不应影响管理员")
	}
}

func TestDeleteUserAuth_LegacySlotWithoutOpenIDBelongsToSeedAdmin(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 单用户时代遗留：没有 open_id 的令牌
	if err := st.SaveUserAuth(&model.FeishuUserAuth{AccessToken: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if got := st.GetUserAuth(); got == nil || got.AccessToken != "legacy" {
		t.Fatalf("无 open_id 的令牌应写入单槽: %+v", got)
	}
	other := "ou_cccccccccccccccccccccccccccccccc"
	if err := st.DeleteUserAuth(other); err != nil {
		t.Fatal(err)
	}
	if st.GetUserAuth() == nil {
		t.Fatal("别人删除授权不应清掉遗留单槽")
	}
	if err := st.DeleteUserAuth(model.SeedAdminOpenID); err != nil {
		t.Fatal(err)
	}
	if st.GetUserAuth() != nil {
		t.Fatal("种子管理员删除授权时，遗留单槽应一并清掉")
	}
}

func TestSessionExpiry(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(model.SeedAdminOpenID)
	if err != nil {
		t.Fatal(err)
	}
	if st.SessionUser(sess.ID) == nil {
		t.Fatal("新会话应有效")
	}
	path := filepath.Join(dir, "workbench_store.json")
	buf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data StoreData
	if err := json.Unmarshal(buf, &data); err != nil {
		t.Fatal(err)
	}
	data.Sessions[sess.ID].ExpiresAt = time.Now().Add(-time.Minute)
	out, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.SessionUser(sess.ID) != nil {
		t.Fatal("过期会话不应再解析出用户")
	}
}

func TestSaveRefreshedUserAuthKeepsNewGrant(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "old", AuthorizedAt: time.Now()}
	if err := store.SaveUserAuth(&old); err != nil {
		t.Fatal(err)
	}
	newGrant := old
	newGrant.AuthorizedAt = old.AuthorizedAt.Add(time.Second)
	newGrant.AccessToken = "new-grant"
	if err := store.SaveUserAuth(&newGrant); err != nil {
		t.Fatal(err)
	}
	old.AccessToken = "old-refreshed"
	if err := store.SaveRefreshedUserAuth(&old); err != nil {
		t.Fatal(err)
	}
	if got := store.GetUserAuthByOpenID(old.OpenID); got == nil || got.AccessToken != "new-grant" {
		t.Fatal("stale refresh replaced a newly bound grant")
	}
	newGrant.AccessToken = "new-refreshed"
	if err := store.SaveRefreshedUserAuth(&newGrant); err != nil {
		t.Fatal(err)
	}
	if got := store.GetUserAuthByOpenID(old.OpenID); got == nil || got.AccessToken != "new-refreshed" {
		t.Fatal("refresh of the current grant was not saved")
	}
}

func TestAdmitOAuthUser_AutoAddsMemberAndBlocksRemoved(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newID := "ou_newmember00000000000000000001"
	u, err := st.AdmitOAuthUser(&model.FeishuUserAuth{OpenID: newID, Name: "新同事", Email: "new@example.com"})
	if err != nil {
		t.Fatalf("auto-admit failed: %v", err)
	}
	if u.Role != model.RoleMember || u.Name != "新同事" || st.UserByOpenID(newID) == nil {
		t.Fatalf("unexpected admitted user: %+v", u)
	}
	if err := st.RemoveWorkbenchUser(newID); err != nil {
		t.Fatalf("remove user failed: %v", err)
	}
	if _, err := st.AdmitOAuthUser(&model.FeishuUserAuth{OpenID: newID, Name: "新同事"}); err != model.ErrNotMember {
		t.Fatalf("removed user should be blocked until admin restores, got %v", err)
	}
	if _, err := st.UpsertWorkbenchUser(newID, "新同事", model.RoleMember); err != nil {
		t.Fatalf("restore user failed: %v", err)
	}
	if u, err := st.AdmitOAuthUser(&model.FeishuUserAuth{OpenID: newID, Name: "新同事"}); err != nil || u.OpenID != newID {
		t.Fatalf("restored user should be admitted again, got u=%+v err=%v", u, err)
	}
}

func TestSessionScopeVersionRequiresLoginAfterReload(t *testing.T) {
	for _, legacy := range []struct {
		name    string
		version string
	}{
		{"missing", ""},
		{"zero", `,"scope_version":0`},
	} {
		t.Run(legacy.name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := NewStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			openID := model.SeedAdminOpenID
			if err := st.SaveUserAuth(&model.FeishuUserAuth{OpenID: openID, AccessToken: "saved-token"}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "workbench_store.json")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var root map[string]json.RawMessage
			if err := json.Unmarshal(raw, &root); err != nil {
				t.Fatal(err)
			}
			expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			root["sessions"] = json.RawMessage(`{"legacy":{"id":"legacy","open_id":"` + openID +
				`","expires_at":"` + expires + `"` + legacy.version + `}}`)
			raw, err = json.Marshal(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			reloaded, err := NewStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.data.Sessions["legacy"] == nil {
				t.Fatal("legacy fixture did not load")
			}
			if reloaded.SessionUser("legacy") != nil {
				t.Fatal("legacy session must require login")
			}
			if a := reloaded.GetUserAuthByOpenID(openID); a == nil || a.AccessToken != "saved-token" {
				t.Fatal("stored OAuth grant was changed")
			}
			session, err := reloaded.CreateSession(openID)
			if err != nil {
				t.Fatal(err)
			}
			if session.ScopeVersion != model.CurrentAuthScopeVersion || reloaded.SessionUser(session.ID) == nil {
				t.Fatalf("new session should be valid: %+v", session)
			}
		})
	}
}
