package feishu

import (
	"encoding/json"
	"strings"
	"testing"

	"ibpc-workbench/model"
)

// 话题里只写本次涉及的仓库名称；没附带私密文档时不写
func TestBuildTopicParagraphs_RepoNames(t *testing.T) {
	doc := &SecureDocResult{DocToken: "doxABC"}
	raw, _ := json.Marshal(buildTopicParagraphs(nil, "通用话题", "问个问题", doc, "陶雨", "后端", " ", "前端"))
	if !strings.Contains(string(raw), "涉及仓库：后端、前端，开发连接信息见文档：doxABC") {
		t.Fatalf("应写出仓库名称和连接文档 ID: %s", raw)
	}
	raw2, _ := json.Marshal(buildTopicParagraphs(nil, "通用话题", "问个问题", nil, "陶雨", "后端"))
	if strings.Contains(string(raw2), "涉及仓库") {
		t.Fatalf("未附带私密文档时不应写仓库: %s", raw2)
	}
}

// 私密文档列出全部仓库并标出默认
func TestBuildDocContent_MultiRepos(t *testing.T) {
	dev := &model.DeveloperProfile{Repos: []model.GitProfile{
		{ID: "repo-1", Name: "后端", RepoURL: "https://g/be.git", Token: "t1"},
		{ID: "repo-2", RepoURL: "git@g:x/fe.git", Token: "t2", Default: true},
	}}
	c := buildDocContent(dev)
	for _, want := range []string{"1. 后端\n", "2. fe（默认）", "https://g/be.git", "git@g:x/fe.git", "t1", "t2"} {
		if !strings.Contains(c, want) {
			t.Fatalf("doc missing %q:\n%s", want, c)
		}
	}
	if dev.Repos[0].Default || dev.Git.RepoURL != "" {
		t.Fatalf("buildDocContent 不应修改入参")
	}
}
