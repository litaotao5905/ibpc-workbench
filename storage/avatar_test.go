package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestUserAvatarRequiresMatchingIdentity(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const memberAvatar = "https://example.com/member.png"
	if err := store.SaveProjectMembers(map[string]model.UserProfileInfo{
		"ou_member": {OpenID: "ou_member", Name: "张三", AvatarURL: memberAvatar},
	}); err != nil {
		t.Fatal(err)
	}
	for _, identity := range []string{"未知", "", "我", "李涛涛", "张", "张三的同事", "ou_mem"} {
		if avatar := store.GetUserAvatar(identity); avatar != "" {
			t.Errorf("GetUserAvatar(%q) = %q, want empty", identity, avatar)
		}
	}
	for _, identity := range []string{"张三", "ou_member"} {
		if avatar := store.GetUserAvatar(identity); avatar != memberAvatar {
			t.Errorf("GetUserAvatar(%q) = %q, want %q", identity, avatar, memberAvatar)
		}
	}
	if avatar := store.GetUserAvatar("bot"); avatar == "" || avatar != store.GetUserAvatar("呆呆鸟") {
		t.Errorf("official bot avatar missing or inconsistent: %q", avatar)
	}
}

func TestConversationCreatorDoesNotInheritLegacyAuth(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"no-auth", "legacy-auth", "known-creator"} {
		conv := &model.Conversation{ID: id}
		if id == "known-creator" {
			conv.CreatorID = model.SeedAdminOpenID
		}
		if err := store.AddConversation(conv); err != nil {
			t.Fatal(err)
		}
	}
	assertUnknown := func(id string) {
		t.Helper()
		got := store.GetConversationByID(id)
		if got == nil || got.CreatorName != "" || got.CreatorAvatar != "" {
			t.Fatalf("unknown creator was populated: %+v", got)
		}
	}
	assertUnknown("no-auth")
	const avatar = "https://example.com/legacy.png"
	if err := store.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: model.SeedAdminOpenID, Name: "李涛涛", AvatarURL: avatar, AccessToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}
	assertUnknown("legacy-auth")
	if got := store.GetConversationByID("known-creator"); got == nil || got.CreatorAvatar != avatar {
		t.Fatalf("creator ID did not resolve to its real avatar: %+v", got)
	}
}
