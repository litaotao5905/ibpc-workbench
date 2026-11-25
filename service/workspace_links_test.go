package service

import (
	"testing"

	"ibpc-workbench/model"
)

func TestUserAvatarsMergeAccountAndProjectProfiles(t *testing.T) {
	root, accounts := newMockService(t)
	project := &model.Project{Name: "头像测试项目", GroupChatID: "oc_avatar_test"}
	if err := root.SaveProject(testAdmin, project); err != nil {
		t.Fatal(err)
	}
	svc, _, err := root.ProjectService(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	const accountAvatar = "https://example.com/account.png"
	const memberAvatar = "https://example.com/member.png"
	if _, err := accounts.AdmitOAuthUser(&model.FeishuUserAuth{OpenID: "ou_account", Name: "账号成员", AvatarURL: accountAvatar}); err != nil {
		t.Fatal(err)
	}
	if err := svc.store.SaveProjectMembers(map[string]model.UserProfileInfo{
		"ou_member": {OpenID: "ou_member", Name: "项目成员", AvatarURL: memberAvatar},
	}); err != nil {
		t.Fatal(err)
	}
	avatars := svc.GetUserAvatars()
	for name, want := range map[string]string{
		"ou_account": accountAvatar, "账号成员": accountAvatar, "ou_member": memberAvatar, "项目成员": memberAvatar,
	} {
		if got := avatars[name]; got != want {
			t.Errorf("avatars[%q] = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"", "我", "未知", "李涛涛"} {
		if got := svc.getUserAvatarByName(name); got != "" {
			t.Errorf("getUserAvatarByName(%q) = %q, want empty", name, got)
		}
		if _, present := avatars[name]; present {
			t.Errorf("unexpected avatar for %q", name)
		}
	}
	if avatars["呆呆鸟"] == "" {
		t.Error("official bot avatar missing")
	}
}

func TestPersonalProjectWorkspaceLinks(t *testing.T) {
	root, _ := newMockService(t)
	project := &model.Project{Name: "第二个项目", GroupChatID: "oc_workspace_test"}
	if err := root.SaveProject(testAdmin, project); err != nil {
		t.Fatal(err)
	}
	otherProject, _, err := root.ProjectService(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := Actor{OpenID: "ou_alice"}, Actor{OpenID: "ou_bob"}
	a, err := root.AddWorkspaceLink(alice, "project", model.WorkspaceLink{
		Source: "drive", Kind: "folder", Name: "云盘目录", Token: "folder_test_a", IsGlobal: true,
	})
	if err != nil || a.ID == "" || a.IsGlobal {
		t.Fatalf("add personal folder: %+v, %v", a, err)
	}
	b, err := root.AddWorkspaceLink(alice, "project", model.WorkspaceLink{
		Source: "wiki", Kind: "node", Name: "知识库节点", SpaceID: "space_test", Token: "node_test_b",
	})
	if err != nil || b.ID == "" {
		t.Fatalf("add personal wiki node: %+v, %v", b, err)
	}
	check := func(svc *WorkbenchService, actor Actor, want ...string) {
		t.Helper()
		got, err := svc.GetWorkspaceLinks(actor, "project")
		if err != nil || len(got) != len(want) {
			t.Fatalf("get links: %+v, %v, want IDs %v", got, err, want)
		}
		for i, id := range want {
			if got[i].ID != id || got[i].IsGlobal {
				t.Errorf("link %d: got %+v, want personal link %s", i, got[i], id)
			}
		}
	}
	check(root, alice, a.ID, b.ID)
	check(root, bob)
	check(otherProject, alice)
	if err := root.RemoveWorkspaceLink(bob, "project", a.ID); err != nil {
		t.Fatal(err)
	}
	if err := otherProject.RemoveWorkspaceLink(alice, "project", a.ID); err != nil {
		t.Fatal(err)
	}
	check(root, alice, a.ID, b.ID)
	if err := root.RemoveWorkspaceLink(alice, "project", a.ID); err != nil {
		t.Fatal(err)
	}
	check(root, alice, b.ID)
}
