package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	for _, c := range svc.GetTaskConversations("task_001") {
		if c.ID == conv.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("自定义标题的会话未归属到开发项")
	}
	if got := svc.GetConversation(conv.ID); got == nil || got.TaskID != "task_001" {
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

func TestGetStatusOptions_Mock(t *testing.T) {
	svc, _ := newMockService(t)
	opts, err := svc.GetStatusOptions()
	if err != nil {
		t.Fatalf("获取状态选项失败: %v", err)
	}
	if len(opts) != 15 || opts[0] != "未开始" || opts[len(opts)-1] != "暂缓" {
		t.Errorf("mock 状态选项异常: %v", opts)
	}
	// 返回副本，修改不影响下次结果
	opts[0] = "被修改"
	again, _ := svc.GetStatusOptions()
	if again[0] != "未开始" {
		t.Errorf("GetStatusOptions 应返回副本")
	}
}

func TestUpdateTaskStatusOption_Mock(t *testing.T) {
	svc, store := newMockService(t)
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskID: "task_001", ConversationTitle: "状态测试"})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}

	task, err := svc.UpdateTaskStatusOption("task_001", "进行中 30%")
	if err != nil {
		t.Fatalf("合法选项更新失败: %v", err)
	}
	if task.Fields["开发状态"] != "进行中 30%" {
		t.Errorf("本地状态列应为选项原文，实际 %v", task.Fields["开发状态"])
	}
	if task.Status != feishu.ParseStatusText("进行中 30%") {
		t.Errorf("Status 应由 ParseStatusText 推导，实际 %s", task.Status)
	}
	if task.Progress != 30 {
		t.Errorf("进度应为 30，实际 %d", task.Progress)
	}
	if got := store.GetTaskByID("task_001"); got == nil || got.Fields["开发状态"] != "进行中 30%" {
		t.Errorf("本地存储未更新")
	}
	msgs := store.GetMessagesByConversationID(conv.ID)
	if len(msgs) == 0 || msgs[len(msgs)-1].SenderType != "system" || !strings.Contains(msgs[len(msgs)-1].Content, "进行中 30%") {
		t.Errorf("应向会话追加状态变更系统消息")
	}

	// 非法选项：报错且不改本地
	_, err = svc.UpdateTaskStatusOption("task_001", "进行中 35%")
	if err == nil || !strings.Contains(err.Error(), "无此状态选项：进行中 35%") {
		t.Fatalf("非法选项应报错「无此状态选项」，实际 %v", err)
	}
	if errors.Is(err, ErrWritebackFailed) {
		t.Errorf("非法选项不应归类为回写失败")
	}
	if got := store.GetTaskByID("task_001"); got.Fields["开发状态"] != "进行中 30%" {
		t.Errorf("非法选项不应修改本地状态")
	}

	if _, err := svc.UpdateTaskStatusOption("task_not_exist", "未开始"); err == nil {
		t.Errorf("不存在的任务应报错")
	}
}

func TestProgressFromOption(t *testing.T) {
	cases := map[string]int{"未开始": 0, "进行中 10%": 10, "进行中90%": 90, "已完成": 100, "已延迟": -1, "暂缓": -1}
	for in, want := range cases {
		if got := progressFromOption(in); got != want {
			t.Errorf("progressFromOption(%q)=%d，期望 %d", in, got, want)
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

// 从带编号的开发项新建话题会默认绑定；去掉绑定后不再计入该开发项，话题仍可发消息；可再绑到同一或另一项。
// 手动去掉后，飞书同步即使在标题里看到编号也不会绑回去。重启后绑定状态仍在。
func TestBindConversation_DefaultUnbindRebindAndSync(t *testing.T) {
	svc, store, cfg := newMockServiceWithCfg(t)

	before := svc.GetTaskByID("task_001").ConversationCount
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskID:            "task_001",
		ConversationTitle: "自定义标题",
	})
	if err != nil {
		t.Fatalf("发起会话失败: %v", err)
	}
	if conv.TaskID != "task_001" || conv.TaskCode != "iBPC-DEV-2026-001" || !conv.BindingManual {
		t.Fatalf("带开发项新建应默认绑定: %+v", conv)
	}
	if svc.GetTaskByID("task_001").ConversationCount != before+1 {
		t.Fatalf("绑定后开发项会话数应为 %d，实际 %d", before+1, svc.GetTaskByID("task_001").ConversationCount)
	}

	// 弹窗里明确不关联：标题即使含编号，同步也不要自动绑上
	general, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskID:            "general",
		ConversationTitle: "iBPC-DEV-2026-001",
	})
	if err != nil {
		t.Fatalf("发起通用会话失败: %v", err)
	}
	if general.TaskID != "" || general.TaskCode != "" || !general.BindingManual {
		t.Fatalf("不关联开发项时不应绑定: %+v", general)
	}

	unbound, err := svc.BindConversation(conv.ID, "")
	if err != nil {
		t.Fatalf("去掉绑定失败: %v", err)
	}
	if unbound.TaskID != "" || unbound.TaskCode != "" || !unbound.BindingManual {
		t.Fatalf("去掉绑定后应清空归属: %+v", unbound)
	}
	if hasConv(svc.GetTaskConversations("task_001"), conv.ID) {
		t.Fatalf("去掉绑定后仍出现在开发项下: %v", convIDs(svc.GetTaskConversations("task_001")))
	}
	if !hasConv(svc.GetGeneralConversations(), conv.ID) {
		t.Fatal("去掉绑定后应归入通用会话")
	}
	if svc.GetTaskByID("task_001").ConversationCount != before {
		t.Fatalf("去掉绑定后会话数应回到 %d，实际 %d", before, svc.GetTaskByID("task_001").ConversationCount)
	}
	if _, _, err := svc.SendMessage(testAdmin, conv.ID, model.SendMessageReq{Content: "去掉绑定后继续讨论"}); err != nil {
		t.Fatalf("去掉绑定后发送消息失败: %v", err)
	}

	svc.fetchGroupTopics = func(chatID string) ([]*feishu.FeishuTopic, error) {
		return []*feishu.FeishuTopic{
			{
				MessageID:  conv.RootMessageID,
				ThreadID:   conv.ThreadID,
				Title:      "iBPC-DEV-2026-001 方案",
				Content:    "开发编号 iBPC-DEV-2026-001",
				CreateTime: time.Now(),
			},
			{
				MessageID:  general.RootMessageID,
				ThreadID:   general.ThreadID,
				Title:      "iBPC-DEV-2026-001",
				Content:    "开发编号 iBPC-DEV-2026-001",
				CreateTime: time.Now(),
			},
			{
				MessageID:  "om_new_topic_code",
				ThreadID:   "omt_new_topic_code",
				Title:      "iBPC-DEV-2026-002 联调",
				Content:    "请看 iBPC-DEV-2026-002",
				CreateTime: time.Now(),
			},
		}, nil
	}
	if err := svc.syncGroupTopicsOnce(); err != nil {
		t.Fatalf("同步话题失败: %v", err)
	}
	if got := store.GetConversationByID(conv.ID); got.TaskID != "" || got.TaskCode != "" {
		t.Fatalf("手动去掉绑定后同步不应绑回: %+v", got)
	}
	if got := store.GetConversationByID(general.ID); got.TaskID != "" || got.TaskCode != "" {
		t.Fatalf("明确不关联的话题不应被同步绑上: %+v", got)
	}
	imported := store.GetConversationByRootID("om_new_topic_code")
	if imported == nil || imported.TaskID != "task_002" || imported.TaskCode != "iBPC-DEV-2026-002" || imported.BindingManual {
		t.Fatalf("群里新话题带编号时应自动绑定且不算手动: %+v", imported)
	}

	rebound, err := svc.BindConversation(conv.ID, "task_002")
	if err != nil {
		t.Fatalf("重新绑定失败: %v", err)
	}
	if rebound.TaskID != "task_002" || rebound.TaskCode != "iBPC-DEV-2026-002" {
		t.Fatalf("应绑到另一开发项: %+v", rebound)
	}
	if hasConv(svc.GetTaskConversations("task_001"), conv.ID) || !hasConv(svc.GetTaskConversations("iBPC-DEV-2026-002"), conv.ID) {
		t.Fatal("重新绑定后筛选结果不正确")
	}
	same, err := svc.BindConversation(conv.ID, "task_001")
	if err != nil || same.TaskID != "task_001" || same.TaskCode != "iBPC-DEV-2026-001" {
		t.Fatalf("应能绑回原开发项: %+v %v", same, err)
	}

	if _, err := svc.BindConversation(conv.ID, "task_missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("不存在的开发项应返回 ErrTaskNotFound，实际 %v", err)
	}
	if _, err := svc.BindConversation("conv_missing", ""); !errors.Is(err, storage.ErrConversationNotFound) {
		t.Fatalf("不存在的会话应返回 ErrConversationNotFound，实际 %v", err)
	}

	reloaded, err := storage.NewStore(cfg.Server.DataDir)
	if err != nil {
		t.Fatalf("重载存储失败: %v", err)
	}
	persisted := reloaded.GetConversationByID(conv.ID)
	if persisted == nil || persisted.TaskID != "task_001" || persisted.TaskCode != "iBPC-DEV-2026-001" || !persisted.BindingManual {
		t.Fatalf("重启后绑定丢失: %+v", persisted)
	}
	if !hasConv(reloaded.GetConversationsByTask("task_001", ""), conv.ID) {
		t.Fatal("重启后按开发项筛选不到该话题")
	}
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
	if tasks, syncing := svc.ListTasks(false, "", "", ""); syncing || len(tasks) == 0 {
		t.Fatalf("disabled sync should return cached tasks: %d, syncing=%v", len(tasks), syncing)
	}
	if count, err := svc.SyncFromBitable(false, true); err != nil || count != len(store.GetAllTasks()) {
		t.Fatalf("disabled explicit sync: count=%d, err=%v", count, err)
	}
	svc.SyncAllLists()
	if requests.Load() != 0 || svc.bitableSyncInFlight() {
		t.Fatalf("disabled Bitable contacted Feishu or marked a refresh in flight: %d", requests.Load())
	}
}
