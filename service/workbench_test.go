package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

func newMockService(t *testing.T) (*WorkbenchService, *storage.Store) {
	t.Helper()
	svc, store, _ := newMockServiceWithCfg(t)
	return svc, store
}

func newMockServiceWithCfg(t *testing.T) (*WorkbenchService, *storage.Store, *config.AppConfig) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.AppConfig{
		Server:  config.ServerConfig{Addr: "127.0.0.1:0", DataDir: dir, Mock: true},
		Feishu:  config.FeishuConfig{AppID: "cli_mock", GroupChatID: "oc_mock", MyUserName: "李涛涛", BotName: "呆呆鸟"},
		Bitable: config.BitableConfig{Enabled: true, FieldMapping: config.FieldMapping{Status: "开发状态", Sort: "排序"}},
	}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	svc := NewWorkbenchService(cfg, store)
	// 开发者画像按人保存：先给管理员保存一份，后面「附带开发环境」的用例都以管理员身份发起
	if _, err := svc.SaveDevProfile(testAdmin, model.DeveloperProfile{
		DeveloperName: "李涛涛",
		Server:        model.ServerProfile{Host: "10.0.0.1", Port: 22, Username: "work"},
		Git:           model.GitProfile{RepoURL: "https://git.example.com/ibpc.git", Branch: "develop"},
	}); err != nil {
		t.Fatalf("保存管理员画像失败: %v", err)
	}
	return svc, store, cfg
}

func TestDispatchTask_RespectsAttachDevProfile(t *testing.T) {
	svc, _ := newMockService(t)
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskID:            "task_001",
		ConversationTitle: "自定义标题",
		AttachDevProfile:  false,
	})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	if conv.DocURL != "" || conv.DocToken != "" {
		t.Errorf("attach_dev_profile=false 时不应创建凭据文档")
	}
	// 自定义标题不含编号，仍应归属开发项
	found := false
	for _, c := range svc.GetSourceConversations(model.DevListID, "task_001") {
		if c.ID == conv.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("自定义标题的会话未归属到开发项")
	}
	if got := svc.GetConversation(conv.ID); got == nil || !got.HasSource(model.DevListID, "task_001") {
		t.Errorf("GetConversation 返回异常: %+v", got)
	}
	if svc.GetConversation("conv_not_exist") != nil {
		t.Errorf("不存在的会话应返回 nil")
	}
}

func TestSendMessage_GeneralConversationGetsMockReply(t *testing.T) {
	svc, _ := newMockService(t)
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "通用问答"})
	if err != nil {
		t.Fatalf("发起通用会话失败: %v", err)
	}
	_, botMsg, err := svc.SendMessage(testAdmin, conv.ID, model.SendMessageReq{Content: "你好"})
	if err != nil {
		t.Fatalf("发送消息失败: %v", err)
	}
	if botMsg == nil {
		t.Errorf("mock 模式下通用会话应收到模拟回复")
	}
}

func TestMock_EveryUserMessageGetsReply(t *testing.T) {
	svc, store := newMockService(t)
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "通用问答"})
	if err != nil {
		t.Fatalf("发起通用会话失败: %v", err)
	}
	// 发起消息（不含任何 @）也应有模拟回复
	hasBot := false
	for _, m := range store.GetMessagesByConversationID(conv.ID) {
		if m.SenderType == "bot" {
			hasBot = true
		}
	}
	if !hasBot {
		t.Errorf("mock 模式下发起会话的首条消息应有模拟回复")
	}
	for i, content := range []string{"第一条普通消息", "第二条普通消息"} {
		_, botMsg, err := svc.SendMessage(testAdmin, conv.ID, model.SendMessageReq{Content: content})
		if err != nil {
			t.Fatalf("第 %d 条消息发送失败: %v", i+1, err)
		}
		if botMsg == nil {
			t.Errorf("mock 模式下第 %d 条消息应有模拟回复", i+1)
		}
	}
}

func TestDispatchTask_ReusesDevDocUntilProfileChanges(t *testing.T) {
	svc, _ := newMockService(t)
	created := 0
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		created++
		token := fmt.Sprintf("doxcn_stub_%d", created)
		return &feishu.SecureDocResult{DocToken: token, DocURL: "https://example.feishu.cn/docx/" + token}, nil
	}

	c1, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", ConversationTitle: "附带凭据1", AttachDevProfile: true})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	// 通用会话也支持附带凭据，且凭据未变化时复用同一份文档
	c2, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "general", ConversationTitle: "附带凭据2", AttachDevProfile: true})
	if err != nil {
		t.Fatalf("发起通用会话失败: %v", err)
	}
	if created != 1 {
		t.Fatalf("凭据未变化时不应重建文档，实际创建 %d 次", created)
	}
	if c1.DocURL == "" || c1.DocURL != c2.DocURL || c1.DocToken != c2.DocToken {
		t.Errorf("两次发起应复用同一份文档: %q vs %q", c1.DocURL, c2.DocURL)
	}
	if url, createdAt, ok := svc.GetDevDocInfo(testAdmin.OpenID); !ok || url != c1.DocURL || createdAt.IsZero() {
		t.Errorf("GetDevDocInfo 异常: %q %v %v", url, createdAt, ok)
	}

	// 不附带凭据时不建文档
	c3, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", ConversationTitle: "不附带"})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	if c3.DocURL != "" || created != 1 {
		t.Errorf("attach_dev_profile=false 不应带文档或新建文档")
	}

	// 「重新生成」立即新建并成为有效版本，之后发起复用新文档
	if _, err := svc.RotateDevDoc(testAdmin.OpenID); err != nil {
		t.Fatalf("RotateDevDoc 失败: %v", err)
	}
	if u, _, ok := svc.GetDevDocInfo(testAdmin.OpenID); !ok || u == c1.DocURL {
		t.Errorf("RotateDevDoc 后应保存新文档记录: %q %v", u, ok)
	}
	c4, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", ConversationTitle: "重建后", AttachDevProfile: true})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	if created != 2 || c4.DocURL == c1.DocURL {
		t.Errorf("RotateDevDoc 后应新建一次文档并复用，created=%d", created)
	}

	// 凭据变化 → 新建
	if _, err := svc.SaveDevProfile(testAdmin, model.DeveloperProfile{Server: model.ServerProfile{Host: "10.0.0.2"}}); err != nil {
		t.Fatalf("修改画像失败: %v", err)
	}
	c5, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", ConversationTitle: "凭据变化", AttachDevProfile: true})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	if created != 3 || c5.DocURL == c4.DocURL {
		t.Errorf("凭据变化后应新建文档，created=%d", created)
	}

	// 创建失败 → 中止发起
	svc.createDevDoc = func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error) {
		return nil, feishu.ErrUserAuthRequired
	}
	keepURL, _, _ := svc.GetDevDocInfo(testAdmin.OpenID)
	if _, err := svc.RotateDevDoc(testAdmin.OpenID); !errors.Is(err, feishu.ErrUserAuthRequired) {
		t.Fatalf("重新生成失败应返回原始错误，实际 %v", err)
	}
	if u, _, ok := svc.GetDevDocInfo(testAdmin.OpenID); !ok || u != keepURL {
		t.Errorf("重新生成失败应保留原有效文档: %q vs %q", u, keepURL)
	}
	svc.store.ClearDevDoc(testAdmin.OpenID)
	if _, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", AttachDevProfile: true}); !errors.Is(err, feishu.ErrUserAuthRequired) {
		t.Errorf("凭据文档创建失败应中止并保留原始错误，实际 %v", err)
	}
}

func convIDs(convs []*model.Conversation) []string {
	ids := make([]string, 0, len(convs))
	for _, c := range convs {
		if c != nil {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func hasConv(convs []*model.Conversation, id string) bool {
	for _, c := range convs {
		if c != nil && c.ID == id {
			return true
		}
	}
	return false
}

func TestDisabledBitableSkipsStartupAndBackgroundRefresh(t *testing.T) {
	var requests atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("Bitable disabled, unexpected request: %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer remote.Close()
	dir := t.TempDir()
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SeedDemoDataIfEmpty(); err != nil {
		t.Fatal(err)
	}
	cfg := &config.AppConfig{
		Server:  config.ServerConfig{DataDir: dir},
		Feishu:  config.FeishuConfig{AppID: "cli_test", AppSecret: "secret", BaseURL: remote.URL},
		Bitable: config.BitableConfig{Enabled: false, AppToken: "bascnTESTTOKEN", TableID: "tbl_test"},
	}
	svc := NewWorkbenchService(cfg, store)
	svc.ForceStartupSync()
	if svc.triggerBitableRefresh() {
		t.Fatal("disabled sync should not start a background refresh")
	}
	if count, err := svc.SyncFromBitable(false, true); err != nil || count != len(store.GetListCache(model.DevListID).Records) || count == 0 {
		t.Fatalf("disabled explicit sync: count=%d, err=%v", count, err)
	}
	svc.SyncAllLists()
	if requests.Load() != 0 || svc.bitableSyncInFlight() {
		t.Fatalf("disabled Bitable contacted Feishu or marked a refresh in flight: %d", requests.Load())
	}
}
