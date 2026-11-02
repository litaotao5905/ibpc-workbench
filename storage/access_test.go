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
	if err := st.ClearUserAuth(); err != nil {
		t.Fatal(err)
	}
	if st.GetUserAuth() != nil {
		t.Fatal("单槽应被清除")
	}
	if got := st.GetUserAuthByOpenID(a.OpenID); got == nil || got.AccessToken != "u-a" {
		t.Fatalf("清除最近一条不应删掉其他人的令牌: %+v", got)
	}
	if st.GetUserAuthByOpenID(b.OpenID) != nil {
		t.Fatal("最近保存的乙应随单槽一起清除")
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
