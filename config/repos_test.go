package config

import (
	"testing"

	"ibpc-workbench/model"
)

// 旧版单仓库画像：读出时迁移为一个默认仓库，旧接口只改 git 时写进默认仓库
func TestMergeDeveloperProfile_LegacyGitMigrates(t *testing.T) {
	old := model.DeveloperProfile{Git: model.GitProfile{RepoURL: "https://g/a.git", Token: "tok-a", Branch: "dev"}}
	got := MergeDeveloperProfile(old, model.DeveloperProfile{Git: model.GitProfile{Branch: "main"}})
	if len(got.Repos) != 1 || !got.Repos[0].Default || got.Repos[0].ID == "" {
		t.Fatalf("repos = %+v", got.Repos)
	}
	if got.Repos[0].Branch != "main" || got.Repos[0].Token != "tok-a" || got.Git.Branch != "main" || got.Git.Token != "tok-a" {
		t.Fatalf("legacy merge wrong: %+v / %+v", got.Repos[0], got.Git)
	}
	if got.Repos[0].DisplayName() != "a" {
		t.Fatalf("display name = %q", got.Repos[0].DisplayName())
	}
}

// 页面提交仓库列表：整体替换；掩码/空 Token 按 ID 保留原值，新仓库分配 ID，默认仓库同步到 Git
func TestMergeDeveloperProfile_Repos(t *testing.T) {
	old := model.DeveloperProfile{Repos: []model.GitProfile{
		{ID: "repo-1", Name: "后端", RepoURL: "https://g/be.git", Token: "tok-be", Default: true},
		{ID: "repo-2", Name: "前端", RepoURL: "https://g/fe.git", Token: "tok-fe"},
	}}
	req := model.DeveloperProfile{Repos: []model.GitProfile{
		{ID: "repo-2", Name: "前端", RepoURL: "https://g/fe.git", Token: MaskedValue, Default: true},
		{Name: "工具", RepoURL: "https://g/tools.git", Token: "tok-tools"},
		{ID: "repo-1", Name: "后端", RepoURL: "https://g/be.git"},
		{}, // 空条目丢弃
	}}
	got := MergeDeveloperProfile(old, req)
	if len(got.Repos) != 3 {
		t.Fatalf("repos = %+v", got.Repos)
	}
	if got.Repos[0].Token != "tok-fe" || !got.Repos[0].Default || got.Repos[2].Token != "tok-be" || got.Repos[2].Default {
		t.Fatalf("token/default wrong: %+v", got.Repos)
	}
	if got.Repos[1].ID != "repo-3" || got.Repos[1].Token != "tok-tools" {
		t.Fatalf("new repo wrong: %+v", got.Repos[1])
	}
	if got.Git.RepoURL != "https://g/fe.git" || got.Git.Token != "tok-fe" {
		t.Fatalf("git not synced to default: %+v", got.Git)
	}
	// 提交空列表 = 删除全部仓库
	none := MergeDeveloperProfile(got, model.DeveloperProfile{Repos: []model.GitProfile{}})
	if len(none.Repos) != 0 || none.Git.RepoURL != "" {
		t.Fatalf("clear failed: %+v / %+v", none.Repos, none.Git)
	}
	// 掩码：每个仓库的 Token 都打码
	m := MaskDeveloperProfile(got)
	for _, r := range m.Repos {
		if r.Token != MaskedValue {
			t.Fatalf("token not masked: %+v", r)
		}
	}
	if got.Repos[0].Token != "tok-fe" {
		t.Fatalf("mask mutated input")
	}
}
