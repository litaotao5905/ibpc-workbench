package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

const (
	testOpenA = "ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testOpenB = "ou_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func newProfile(host, token string) *model.DeveloperProfile {
	return &model.DeveloperProfile{
		DeveloperName: "dev-" + host,
		Server:        model.ServerProfile{Host: host, Port: 22, Password: "pwd-" + host},
		Git:           model.GitProfile{RepoURL: "https://g/" + host + ".git", Token: token},
		CustomEnv:     map[string]string{"K": host},
	}
}

func TestStore_DevProfilePerUser(t *testing.T) {
	store, dir := newSeededStore(t)
	if store.GetDevProfile(testOpenA) != nil || store.CountDevProfiles() != 0 {
		t.Fatal("新库不应有任何画像")
	}
	if err := store.SaveDevProfile(testOpenA, newProfile("10.0.0.1", "tok-a")); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDevProfile(testOpenB, newProfile("10.0.0.2", "tok-b")); err != nil {
		t.Fatal(err)
	}
	if got := store.GetDevProfile(testOpenA); got == nil || got.Server.Host != "10.0.0.1" || got.Git.Token != "tok-a" {
		t.Fatalf("甲的画像不对: %+v", got)
	}
	if got := store.GetDevProfile(testOpenB); got == nil || got.Server.Host != "10.0.0.2" || got.Git.Token != "tok-b" {
		t.Fatalf("乙的画像被甲覆盖: %+v", got)
	}

	// 返回深拷贝：改返回值（含 map）不影响库内
	got := store.GetDevProfile(testOpenA)
	got.Server.Host = "changed"
	got.CustomEnv["K"] = "changed"
	if again := store.GetDevProfile(testOpenA); again.Server.Host != "10.0.0.1" || again.CustomEnv["K"] != "10.0.0.1" {
		t.Errorf("GetDevProfile 应返回深拷贝: %+v", again)
	}
	// 保存的是副本：保存后再改入参不影响库内
	in := newProfile("10.0.0.3", "tok-c")
	if err := store.SaveDevProfile(testOpenA, in); err != nil {
		t.Fatal(err)
	}
	in.CustomEnv["K"] = "mutated"
	if again := store.GetDevProfile(testOpenA); again.CustomEnv["K"] != "10.0.0.3" {
		t.Errorf("SaveDevProfile 应保存副本: %+v", again)
	}

	// 重启后仍在，且互不影响
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.CountDevProfiles() != 2 || reopened.GetDevProfile(testOpenA).Server.Host != "10.0.0.3" || reopened.GetDevProfile(testOpenB).Server.Host != "10.0.0.2" {
		t.Fatalf("画像未持久化或串号: %+v / %+v", reopened.GetDevProfile(testOpenA), reopened.GetDevProfile(testOpenB))
	}

	// 删除只影响本人
	if err := reopened.SaveDevProfile(testOpenA, nil); err != nil {
		t.Fatal(err)
	}
	if reopened.GetDevProfile(testOpenA) != nil || reopened.GetDevProfile(testOpenB) == nil {
		t.Fatal("删除甲的画像不应影响乙")
	}
	if err := reopened.SaveDevProfile("  ", newProfile("x", "y")); err == nil {
		t.Fatal("open_id 为空应报错")
	}
	if reopened.GetDevProfile("") != nil {
		t.Fatal("open_id 为空不应查到任何画像")
	}
}

// 落盘失败要回滚内存，避免内存里出现磁盘上没有的画像 / 文档记录
func TestStore_DevProfileAndDocRollBackWhenSaveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受目录权限限制，无法构造落盘失败")
	}
	store, dir := newSeededStore(t)
	if err := store.SaveDevProfile(testOpenA, newProfile("10.0.0.1", "tok-a")); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDevDoc(testOpenA, &model.DevDocRecord{Token: "doc_a", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)

	if err := store.SaveDevProfile(testOpenA, newProfile("10.9.9.9", "tok-new")); err == nil {
		t.Fatal("目录不可写，保存应失败")
	}
	if got := store.GetDevProfile(testOpenA); got == nil || got.Server.Host != "10.0.0.1" {
		t.Fatalf("保存失败后应回滚到旧画像: %+v", got)
	}
	if err := store.SaveDevProfile(testOpenB, newProfile("10.0.0.2", "tok-b")); err == nil {
		t.Fatal("目录不可写，保存应失败")
	}
	if store.GetDevProfile(testOpenB) != nil {
		t.Fatal("新增失败后不应留下乙的画像")
	}
	if err := store.ClearDevDoc(testOpenA); err == nil {
		t.Fatal("目录不可写，清除应失败")
	}
	if store.GetDevDoc(testOpenA) == nil {
		t.Fatal("清除失败后应回滚，文档记录还在")
	}
}

func TestStore_DevDocPerUser(t *testing.T) {
	store, dir := newSeededStore(t)
	if store.GetDevDoc(testOpenA) != nil {
		t.Fatal("新库不应有凭据文档记录")
	}
	now := time.Now().Truncate(time.Second)
	if err := store.SaveDevDoc(testOpenA, &model.DevDocRecord{Token: "doxcn_a", URL: "https://x/docx/doxcn_a", Hash: "h1", CreatedAt: now, OwnerOpenID: testOpenA}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDevDoc(testOpenB, &model.DevDocRecord{Token: "doxcn_b", URL: "https://x/docx/doxcn_b", Hash: "h2", CreatedAt: now, OwnerOpenID: testOpenB}); err != nil {
		t.Fatal(err)
	}
	// 各人只看得到自己的
	if got := store.GetDevDoc(testOpenA); got == nil || got.Token != "doxcn_a" {
		t.Fatalf("甲的文档记录不对: %+v", got)
	}
	if got := store.GetDevDoc(testOpenB); got == nil || got.Token != "doxcn_b" {
		t.Fatalf("乙的文档记录被甲覆盖: %+v", got)
	}
	// 返回副本
	got := store.GetDevDoc(testOpenA)
	got.Token = "changed"
	if store.GetDevDoc(testOpenA).Token != "doxcn_a" {
		t.Error("GetDevDoc 应返回副本")
	}
	// 重启后仍在
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rec := reopened.GetDevDoc(testOpenA); rec == nil || rec.Hash != "h1" || !rec.CreatedAt.Equal(now) {
		t.Fatalf("凭据文档记录未持久化: %+v", rec)
	}
	// 清除只影响本人
	if err := reopened.ClearDevDoc(testOpenA); err != nil {
		t.Fatal(err)
	}
	if reopened.GetDevDoc(testOpenA) != nil {
		t.Error("清除后应为 nil")
	}
	if reopened.GetDevDoc(testOpenB) == nil {
		t.Error("清除甲的记录不应影响乙")
	}
}

// 旧版全局单条记录里可能混有多人的凭据：加载时作废，不按人沿用
func TestStore_LegacyGlobalDevDocIsDiscarded(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]interface{}{
		"dev_doc": map[string]interface{}{
			"token": "doxcn_legacy", "url": "https://x/docx/doxcn_legacy", "hash": "h", "owner_open_id": testOpenB,
		},
	}
	buf, _ := json.Marshal(legacy)
	path := filepath.Join(dir, "workbench_store.json")
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if store.GetDevDoc(testOpenB) != nil || store.GetDevDoc(model.SeedAdminOpenID) != nil {
		t.Fatal("旧版全局文档记录不应被迁移给任何人")
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(onDisk), "doxcn_legacy") {
		t.Errorf("作废后的旧记录应从文件里清掉:\n%s", onDisk)
	}
}

func TestStore_RemoveMemberDropsProfileAndDoc(t *testing.T) {
	store, _ := newSeededStore(t)
	if _, err := store.UpsertWorkbenchUser(testOpenA, "甲", model.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertWorkbenchUser(testOpenB, "乙", model.RoleMember); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{testOpenA, testOpenB} {
		if err := store.SaveDevProfile(id, newProfile("h-"+id[3:6], "tok")); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveDevDoc(id, &model.DevDocRecord{Token: "doc-" + id[3:6]}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RemoveWorkbenchUser(testOpenA); err != nil {
		t.Fatal(err)
	}
	if store.GetDevProfile(testOpenA) != nil || store.GetDevDoc(testOpenA) != nil {
		t.Error("移除成员后，其画像与私密文档记录应一并删除")
	}
	if store.GetDevProfile(testOpenB) == nil || store.GetDevDoc(testOpenB) == nil {
		t.Error("移除甲不应影响乙")
	}
}
