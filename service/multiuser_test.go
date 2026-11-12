package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// 多用户场景用到的三个登录用户：管理员（种子）与两名成员
var (
	testAdmin   = Actor{OpenID: model.SeedAdminOpenID, Name: "李涛涛"}
	testMemberA = Actor{OpenID: "ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "陶雨"}
	testMemberB = Actor{OpenID: "ou_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "王五"}
)

func profileFor(host, password, token string) model.DeveloperProfile {
	return model.DeveloperProfile{
		Server: model.ServerProfile{Host: host, Port: 22, Username: "u-" + host, Password: password},
		Git:    model.GitProfile{RepoURL: "https://git.example.com/" + host + ".git", Token: token, Branch: "dev"},
	}
}

func TestDevProfile_PerUserIsolationAndMerge(t *testing.T) {
	svc, _ := newMockService(t)
	if _, err := svc.SaveDevProfile(testMemberA, profileFor("10.1.1.1", "pwd-a", "tok-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDevProfile(testMemberB, profileFor("10.2.2.2", "pwd-b", "tok-b")); err != nil {
		t.Fatal(err)
	}
	a, b, adm := svc.GetDevProfile(testMemberA.OpenID), svc.GetDevProfile(testMemberB.OpenID), svc.GetDevProfile(testAdmin.OpenID)
	if a.Server.Host != "10.1.1.1" || a.Server.Password != "pwd-a" || a.Git.Token != "tok-a" {
		t.Errorf("甲的画像不对: %+v", a)
	}
	if b.Server.Host != "10.2.2.2" || b.Server.Password != "pwd-b" || b.Git.Token != "tok-b" {
		t.Errorf("乙的画像被覆盖: %+v", b)
	}
	if adm.Server.Host != "10.0.0.1" {
		t.Errorf("管理员的画像不应被成员改动: %+v", adm)
	}
	if a.FeishuOpenID != testMemberA.OpenID || b.FeishuOpenID != testMemberB.OpenID {
		t.Errorf("画像应归属保存它的人: %q %q", a.FeishuOpenID, b.FeishuOpenID)
	}
	if a.DeveloperName != "陶雨" {
		t.Errorf("没填姓名时应默认用飞书姓名，实际 %q", a.DeveloperName)
	}

	// 没保存过的人拿到的是空画像，不是别人的
	none := svc.GetDevProfile("ou_cccccccccccccccccccccccccccccccc")
	if none.Server.Host != "" || none.Server.Password != "" || none.Git.Token != "" || none.Server.Port != 22 {
		t.Errorf("未保存过的人应得到空画像: %+v", none)
	}

	// 页面提交的归属不被接受；掩码 / 空值不覆盖原密码和 Token
	got, err := svc.SaveDevProfile(testMemberA, model.DeveloperProfile{
		FeishuOpenID: testMemberB.OpenID,
		Server:       model.ServerProfile{Host: "10.1.1.9", Password: config.MaskedValue},
		Git:          model.GitProfile{Token: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.FeishuOpenID != testMemberA.OpenID || got.Server.Host != "10.1.1.9" || got.Server.Password != "pwd-a" || got.Git.Token != "tok-a" {
		t.Errorf("合并结果不对: %+v", got)
	}
	if svc.GetDevProfile(testMemberB.OpenID).Server.Host != "10.2.2.2" {
		t.Error("甲保存画像不应影响乙")
	}

	// 「我的姓名 / 开发者过滤标识」：默认是飞书姓名，本人可以改，只影响本人
	if n := svc.FilterName(testMemberB); n != "王五" {
		t.Errorf("乙的过滤姓名应为飞书姓名，实际 %q", n)
	}
	if _, err := svc.SaveDevProfile(testMemberA, model.DeveloperProfile{DeveloperName: "Taoyu"}); err != nil {
		t.Fatal(err)
	}
	if n := svc.FilterName(testMemberA); n != "Taoyu" {
		t.Errorf("甲改名后过滤姓名应为 Taoyu，实际 %q", n)
	}
	if n := svc.FilterName(testMemberB); n != "王五" {
		t.Errorf("甲改名不应影响乙，实际 %q", n)
	}

	if _, err := svc.SaveDevProfile(Actor{}, profileFor("x", "y", "z")); !errors.Is(err, ErrNoActor) {
		t.Errorf("没有登录用户应返回 ErrNoActor，实际 %v", err)
	}
}

// 回归：成员发起会话时，私密文档必须用「他自己的」画像生成，绝不能写进管理员（或任何别人）的密码
func TestDispatchTask_DocIsBuiltFromActorsOwnProfile(t *testing.T) {
	svc, _ := newMockService(t)
	if _, err := svc.SaveDevProfile(testAdmin, profileFor("10.0.0.1", "ADMIN-SECRET-PWD", "ADMIN-SECRET-TOKEN")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDevProfile(testMemberA, profileFor("10.1.1.1", "pwd-a", "tok-a")); err != nil {
		t.Fatal(err)
	}
	var seen []model.DeveloperProfile
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		seen = append(seen, *dev)
		token := fmt.Sprintf("doxcn_%d", len(seen))
		return &feishu.SecureDocResult{DocToken: token, DocURL: "https://x/docx/" + token, ContentHash: feishu.DevProfileHash(dev)}, nil
	}

	cA, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "甲的话题", AttachDevProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Server.Host != "10.1.1.1" || seen[0].Server.Password != "pwd-a" || seen[0].Git.Token != "tok-a" {
		t.Fatalf("成员甲的文档应由甲自己的画像生成: %+v", seen)
	}
	for _, s := range seen {
		blob, _ := json.Marshal(s)
		if strings.Contains(string(blob), "ADMIN-SECRET") || strings.Contains(string(blob), "10.0.0.1") {
			t.Fatalf("成员的文档里出现了管理员的凭据: %s", blob)
		}
	}

	cAdm, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "管理员的话题", AttachDevProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[1].Server.Password != "ADMIN-SECRET-PWD" {
		t.Fatalf("管理员的文档应由管理员自己的画像生成: %+v", seen)
	}
	if cA.DocToken == "" || cA.DocToken == cAdm.DocToken {
		t.Errorf("两人不应共用一份文档: %q %q", cA.DocToken, cAdm.DocToken)
	}
}

func TestDispatchTask_AttachWithoutOwnProfileFails(t *testing.T) {
	svc, _ := newMockService(t)
	called := false
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		called = true
		return &feishu.SecureDocResult{DocToken: "doxcn_x", DocURL: "https://x/docx/doxcn_x"}, nil
	}
	// 管理员有画像，但成员甲没有：不能拿管理员的去生成，也不能生成一份空文档
	before := len(svc.GetAllConversations())
	_, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "x", AttachDevProfile: true})
	if !errors.Is(err, ErrDevProfileEmpty) {
		t.Fatalf("没有保存过画像应返回 ErrDevProfileEmpty，实际 %v", err)
	}
	if called {
		t.Error("不应创建文档")
	}
	if n := len(svc.GetAllConversations()); n != before {
		t.Errorf("失败时不应留下会话，会话数 %d → %d", before, n)
	}
	// 不附带凭据时照常能发起
	if _, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "x"}); err != nil {
		t.Fatalf("不附带凭据应能发起: %v", err)
	}
}

func TestDevDoc_PerUserInfoAndRotate(t *testing.T) {
	svc, store := newMockService(t)
	if _, err := svc.SaveDevProfile(testMemberA, profileFor("10.1.1.1", "pwd-a", "tok-a")); err != nil {
		t.Fatal(err)
	}
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		token := "doxcn_" + dev.Server.Host
		return &feishu.SecureDocResult{DocToken: token, DocURL: "https://x/docx/" + token}, nil
	}
	cA, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "甲", AttachDevProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	cAdm, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "管理员", AttachDevProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	urlA, _, okA := svc.GetDevDocInfo(testMemberA.OpenID)
	urlAdm, _, okAdm := svc.GetDevDocInfo(testAdmin.OpenID)
	if !okA || urlA != cA.DocURL || !okAdm || urlAdm != cAdm.DocURL || urlA == urlAdm {
		t.Fatalf("两人各有各的文档: %q %q", urlA, urlAdm)
	}
	if _, _, ok := svc.GetDevDocInfo(testMemberB.OpenID); ok {
		t.Fatal("乙没有文档，不能看到别人的")
	}

	var deleted []string
	svc.deleteDevDoc = func(token string) error {
		deleted = append(deleted, token)
		if token == "doxcn_old_admin" {
			return errors.New("permission denied")
		}
		return nil
	}
	// 乙「重新生成」：什么都不删，不影响别人
	if _, err := svc.RotateDevDoc(testMemberB.OpenID); !errors.Is(err, ErrDevProfileEmpty) || len(deleted) != 0 {
		t.Fatalf("乙没有画像，应提示先保存配置且无事发生: %v %v", err, deleted)
	}
	if _, _, ok := svc.GetDevDocInfo(testMemberA.OpenID); !ok {
		t.Fatal("乙的操作不应影响甲")
	}

	// mock 模式生成的记录不会去飞书删除
	if w, err := svc.RotateDevDoc(testMemberA.OpenID); err != nil || w != "" || len(deleted) != 0 {
		t.Fatalf("mock 文档不应调用删除: %q %v %v", w, err, deleted)
	}
	if u, _, ok := svc.GetDevDocInfo(testMemberA.OpenID); !ok || u == "" {
		t.Fatal("甲重新生成后应保存新文档记录")
	}
	if _, _, ok := svc.GetDevDocInfo(testAdmin.OpenID); !ok {
		t.Fatal("甲重新生成不应影响管理员的记录")
	}

	// 真实文档：删除成功 → 无 warning；删除失败 → 有 warning（带文档地址），记录照常清掉
	if err := store.SaveDevDoc(testMemberA.OpenID, &model.DevDocRecord{Token: "doxcn_real_a", URL: "https://x/docx/doxcn_real_a"}); err != nil {
		t.Fatal(err)
	}
	if w, err := svc.RotateDevDoc(testMemberA.OpenID); err != nil || w != "" || len(deleted) != 1 || deleted[0] != "doxcn_real_a" {
		t.Fatalf("应删除旧文档: %q %v %v", w, err, deleted)
	}
	if err := store.SaveDevDoc(testAdmin.OpenID, &model.DevDocRecord{Token: "doxcn_old_admin", URL: "https://x/docx/doxcn_old_admin"}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.RotateDevDoc(testAdmin.OpenID)
	if err != nil {
		t.Fatalf("删除失败不算错误: %v", err)
	}
	if !strings.Contains(w, "https://x/docx/doxcn_old_admin") {
		t.Errorf("删除失败应提示手动删除并带上文档地址: %q", w)
	}
	if u, _, ok := svc.GetDevDocInfo(testAdmin.OpenID); !ok || strings.Contains(u, "doxcn_old_admin") {
		t.Errorf("删除旧文档失败时新文档仍应成为有效版本: %q %v", u, ok)
	}
	if _, err := svc.RotateDevDoc(""); !errors.Is(err, ErrNoActor) {
		t.Errorf("没有登录用户应返回 ErrNoActor，实际 %v", err)
	}
}

func TestDispatchAndSend_UseLoginUserIdentity(t *testing.T) {
	svc, _ := newMockService(t)
	conv, imsg, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "甲的话题"})
	if err != nil {
		t.Fatal(err)
	}
	if conv.CreatorID != testMemberA.OpenID || conv.CreatorName != "陶雨" {
		t.Errorf("发起人应是登录人甲: %q %q", conv.CreatorID, conv.CreatorName)
	}
	if imsg.SenderName != "陶雨" {
		t.Errorf("发起消息的发送人应是甲，实际 %q", imsg.SenderName)
	}

	u, _, err := svc.SendMessage(testMemberB, conv.ID, model.SendMessageReq{Content: "乙发的"})
	if err != nil {
		t.Fatal(err)
	}
	if u.SenderName != "王五" {
		t.Errorf("乙发消息，发送人应是乙，实际 %q", u.SenderName)
	}
	u, _, err = svc.SendMessage(testAdmin, conv.ID, model.SendMessageReq{Content: "管理员发的"})
	if err != nil || u.SenderName != "李涛涛" {
		t.Errorf("管理员发消息，发送人应是管理员，实际 %v %v", u, err)
	}
	withAvatar := Actor{OpenID: testMemberA.OpenID, Name: "陶雨", AvatarURL: "https://a.example/avatar.png"}
	u, _, err = svc.SendMessage(withAvatar, conv.ID, model.SendMessageReq{Content: "带头像"})
	if err != nil || u.SenderAvatar != "https://a.example/avatar.png" {
		t.Errorf("应使用登录信息里的头像: %v %v", u, err)
	}
	// 没有姓名时退回 open_id，而不是别人的名字
	u, _, err = svc.SendMessage(Actor{OpenID: testMemberB.OpenID}, conv.ID, model.SendMessageReq{Content: "无名"})
	if err != nil || u.SenderName != testMemberB.OpenID {
		t.Errorf("没有姓名时应退回 open_id: %v %v", u, err)
	}

	if _, _, err := svc.SendMessage(Actor{}, conv.ID, model.SendMessageReq{Content: "x"}); !errors.Is(err, ErrNoActor) {
		t.Errorf("没有登录用户应返回 ErrNoActor，实际 %v", err)
	}
	if _, _, err := svc.DispatchTask(Actor{}, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "x"}); !errors.Is(err, ErrNoActor) {
		t.Errorf("没有登录用户应返回 ErrNoActor，实际 %v", err)
	}
}

// 回归：陶雨发起的通用话题，群里正文里的【发起人】必须是陶雨，且私密文档只以纯文本 ID 出现
func TestDispatchTask_OnlineTopicShowsLoginUserAndPlainTextDocID(t *testing.T) {
	svc, _, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "s"
	cfg.Feishu.GroupChatID = "oc_test"

	var mu sync.Mutex
	var content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/open-apis/im/v1/messages" {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		content = body.Content
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_new","thread_id":"omt_new"}}`))
	}))
	defer srv.Close()
	cfg.Feishu.BaseURL = srv.URL
	svc.client.SetUserAuth(&model.FeishuUserAuth{OpenID: testMemberA.OpenID, AccessToken: "u-at", ExpiresAt: time.Now().Add(time.Hour)})
	if _, err := svc.SaveDevProfile(testMemberA, profileFor("10.1.1.1", "pwd-a", "tok-a")); err != nil {
		t.Fatal(err)
	}
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		return &feishu.SecureDocResult{DocToken: "doxcnSECRETID", DocURL: "https://feishu.cn/docx/doxcnSECRETID"}, nil
	}

	conv, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "通用研发协同问答", AttachDevProfile: true})
	if err != nil {
		t.Fatalf("DispatchTask: %v", err)
	}
	if conv.CreatorID != testMemberA.OpenID || conv.CreatorName != "陶雨" {
		t.Errorf("会话发起人不对: %q %q", conv.CreatorID, conv.CreatorName)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(content, "【发起人】：陶雨") {
		t.Errorf("群里的发起人应是陶雨: %s", content)
	}
	for _, bad := range []string{"李涛涛", "https://", "feishu.cn", `"tag":"a"`, "10.1.1.1", "pwd-a", "tok-a"} {
		if strings.Contains(content, bad) {
			t.Errorf("话题正文不应包含 %q: %s", bad, content)
		}
	}
	if !strings.Contains(content, "doxcnSECRETID") {
		t.Errorf("话题正文应带私密文档 ID（纯文本）: %s", content)
	}
}

func TestClearUserAuth_OnlyOwn(t *testing.T) {
	svc, store := newMockService(t)
	save := func(a Actor, token string) {
		t.Helper()
		if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: a.OpenID, AccessToken: token, Name: a.Name}); err != nil {
			t.Fatal(err)
		}
	}
	save(testAdmin, "u-admin")
	save(testMemberA, "u-a")

	// 乙从没授权过，点「解除授权」：不能删掉管理员或甲的令牌（旧版会把单槽里的管理员令牌删掉）
	if err := svc.ClearUserAuth(testMemberB.OpenID); err != nil {
		t.Fatal(err)
	}
	if store.GetUserAuthByOpenID(testAdmin.OpenID) == nil || store.GetUserAuthByOpenID(testMemberA.OpenID) == nil {
		t.Fatal("乙解除授权不应删掉别人的令牌")
	}
	if got := store.GetUserAuth(); got == nil || got.OpenID != testAdmin.OpenID {
		t.Fatalf("乙解除授权不应清掉旧版单槽里的管理员: %+v", got)
	}

	// 甲自己解除：只删甲的；客户端上装载的甲的令牌也被卸掉
	svc.WithActor(testMemberA.OpenID, func() {
		if cur := svc.client.GetUserAuth(); cur == nil || cur.OpenID != testMemberA.OpenID {
			t.Fatalf("应装载甲的令牌: %+v", cur)
		}
		if err := svc.ClearUserAuth(testMemberA.OpenID); err != nil {
			t.Fatal(err)
		}
		if svc.client.GetUserAuth() != nil {
			t.Error("甲的令牌应已从客户端卸掉")
		}
	})
	if store.GetUserAuthByOpenID(testMemberA.OpenID) != nil {
		t.Error("甲的令牌应被删除")
	}
	if store.GetUserAuthByOpenID(testAdmin.OpenID) == nil {
		t.Error("管理员的令牌不应受影响")
	}

	if err := svc.ClearUserAuth(""); !errors.Is(err, ErrNoActor) {
		t.Errorf("没有登录用户应返回 ErrNoActor，实际 %v", err)
	}
}

func TestTokenFor_LegacyTokenWithoutOpenIDBelongsToSeedAdmin(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.SaveUserAuth(&model.FeishuUserAuth{AccessToken: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if got := svc.tokenForLocked(testAdmin.OpenID); got == nil || got.AccessToken != "legacy" {
		t.Errorf("遗留令牌应归种子管理员: %+v", got)
	}
	if got := svc.tokenForLocked(testMemberA.OpenID); got != nil {
		t.Errorf("遗留令牌不能给其他人使用: %+v", got)
	}
}

func TestRequireActor_RejectsForeignToken(t *testing.T) {
	svc, _ := newMockService(t)
	svc.client.SetUserAuth(&model.FeishuUserAuth{OpenID: testAdmin.OpenID, AccessToken: "u-admin", ExpiresAt: time.Now().Add(time.Hour)})
	if _, _, err := svc.DispatchTask(testMemberA, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "x"}); !errors.Is(err, ErrAuthMismatch) {
		t.Errorf("装载的是管理员的令牌，甲发起应被拒绝，实际 %v", err)
	}
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "x"})
	if err != nil {
		t.Fatalf("令牌属于本人应可发起: %v", err)
	}
	if _, _, err := svc.SendMessage(testMemberA, conv.ID, model.SendMessageReq{Content: "x"}); !errors.Is(err, ErrAuthMismatch) {
		t.Errorf("装载的是管理员的令牌，甲发消息应被拒绝，实际 %v", err)
	}
}

// 飞书里话题的根消息已被删除：必须明确报错、不落库，不能假装发送成功
func TestSendMessage_RemoteRootGoneReturnsError(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.AppSecret = "s"
	replyCode := 99992354
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/reply") {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"code":%d,"msg":"message_id not exist"}`, replyCode)
	}))
	defer srv.Close()
	cfg.Feishu.BaseURL = srv.URL
	svc.client.SetUserAuth(&model.FeishuUserAuth{OpenID: testAdmin.OpenID, AccessToken: "u-at", ExpiresAt: time.Now().Add(time.Hour)})
	addRemoteConv(t, store, "conv_om_gone", "om_gone", "omt_gone", time.Now())
	before := len(store.GetMessagesByConversationID("conv_om_gone"))

	_, _, err := svc.SendMessage(testAdmin, "conv_om_gone", model.SendMessageReq{Content: "还在吗"})
	if !errors.Is(err, ErrRemoteMessageNotFound) {
		t.Fatalf("根消息不存在应返回 ErrRemoteMessageNotFound，实际 %v", err)
	}
	if n := len(store.GetMessagesByConversationID("conv_om_gone")); n != before {
		t.Errorf("失败时不应落库，消息数 %d → %d", before, n)
	}

	// 其他飞书业务错误同样是失败、不落库，且不被当成「根消息不存在」
	replyCode = 230001
	_, _, err = svc.SendMessage(testAdmin, "conv_om_gone", model.SendMessageReq{Content: "再试"})
	if err == nil || errors.Is(err, ErrRemoteMessageNotFound) {
		t.Fatalf("其他业务错误应作为发送失败返回，实际 %v", err)
	}
	if n := len(store.GetMessagesByConversationID("conv_om_gone")); n != before {
		t.Errorf("失败时不应落库，消息数 %d → %d", before, n)
	}
}
