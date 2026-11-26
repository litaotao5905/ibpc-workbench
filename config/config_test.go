package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"ibpc-workbench/model"
)

func newTestConfig(t *testing.T) *AppConfig {
	t.Helper()
	dir := t.TempDir()
	cfg := &AppConfig{
		Feishu: FeishuConfig{
			AppID:      "cli_test",
			AppSecret:  "secret-with-*-star",
			MyUserName: "张三",
		},
		Bitable: BitableConfig{
			AppToken:    "app_token_test",
			TableID:     "tbl_test",
			ViewID:      "vew_test",
			CurrentUser: "张三",
			FieldMapping: FieldMapping{
				Code:        "编号",
				Title:       "标题",
				Description: "说明",
				Status:      "开发状态",
				Priority:    "优先级",
				Assignee:    "开发人员",
				Deadline:    "完成时间",
				Module:      "模块",
			},
		},
	}
	cfg.Developer.Server.Password = "pwd"
	cfg.Developer.Git.Token = "tok"
	cfg.Developer.CustomEnv = map[string]string{"A": "1", "B": "2"}
	cfg.filePath = filepath.Join(dir, "config.yaml")
	cfg.applyDefaults()
	return cfg
}

func TestUpdateFromWeb_KeepsUnsubmittedFields(t *testing.T) {
	cfg := newTestConfig(t)

	// 前端只提交了部分字段：view_id、description/deadline 映射未提交，密钥为掩码
	req := cfg.ToSafeWeb()
	req.Bitable.ViewID = ""
	req.Bitable.FieldMapping.Description = ""
	req.Bitable.FieldMapping.Deadline = ""
	req.Bitable.FieldMapping.Title = "新标题列"
	req.Feishu.AppID = ""
	// 开发者画像按人保存，不再经由 UpdateFromWeb 写入全局配置：提交了也应被忽略
	req.Developer.Server.Host = "9.9.9.9"
	req.Developer.Server.Password = "overwrite-pwd"
	req.Developer.CustomEnv = map[string]string{"A": MaskedValue, "C": "3"}

	if err := cfg.UpdateFromWeb(req); err != nil {
		t.Fatalf("UpdateFromWeb 失败: %v", err)
	}

	snap := cfg.Snapshot()
	if snap.Bitable.ViewID != "vew_test" {
		t.Errorf("view_id 被清空: %q", snap.Bitable.ViewID)
	}
	if snap.Bitable.FieldMapping.Description != "说明" || snap.Bitable.FieldMapping.Deadline != "完成时间" {
		t.Errorf("未提交的字段映射被清空: %+v", snap.Bitable.FieldMapping)
	}
	if snap.Bitable.FieldMapping.Title != "新标题列" {
		t.Errorf("提交的字段映射未生效: %q", snap.Bitable.FieldMapping.Title)
	}
	if snap.Feishu.AppID != "cli_test" {
		t.Errorf("空 app_id 覆盖了原值: %q", snap.Feishu.AppID)
	}
	if snap.Feishu.AppSecret != "secret-with-*-star" {
		t.Errorf("掩码提交后密钥被修改")
	}
	if snap.Developer.Server.Host != "" || snap.Developer.Server.Password != "pwd" || snap.Developer.Git.Token != "tok" {
		t.Errorf("UpdateFromWeb 不应再改动 developer 段: %+v", snap.Developer)
	}
	if snap.Developer.CustomEnv["A"] != "1" || snap.Developer.CustomEnv["B"] != "2" || len(snap.Developer.CustomEnv) != 2 {
		t.Errorf("UpdateFromWeb 不应再改动 developer.custom_env: %v", snap.Developer.CustomEnv)
	}

	info, err := os.Stat(cfg.filePath)
	if err != nil {
		t.Fatalf("配置文件未写盘: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("配置文件权限应为 0600，实际 %v", info.Mode().Perm())
	}
}

func TestUpdateFromWeb_SecretContainingStar(t *testing.T) {
	cfg := newTestConfig(t)
	req := cfg.ToSafeWeb()
	req.Feishu.AppSecret = "new*secret*value"
	if err := cfg.UpdateFromWeb(req); err != nil {
		t.Fatalf("UpdateFromWeb 失败: %v", err)
	}
	if got := cfg.Snapshot().Feishu.AppSecret; got != "new*secret*value" {
		t.Errorf("含 * 的真实密钥未被保存")
	}
}

func TestToSafeWeb_MasksSecrets(t *testing.T) {
	cfg := newTestConfig(t)
	safe := cfg.ToSafeWeb()
	if safe.Feishu.AppSecret != MaskedValue || safe.Developer.Server.Password != MaskedValue || safe.Developer.Git.Token != MaskedValue {
		t.Errorf("密钥字段未统一掩码")
	}
	if safe.Developer.CustomEnv["A"] != MaskedValue {
		t.Errorf("CustomEnv 值未掩码")
	}
	// 掩码不应影响内部数据
	if cfg.Snapshot().Developer.CustomEnv["A"] != "1" {
		t.Errorf("ToSafeWeb 修改了内部 CustomEnv")
	}
}

func TestUpdateFromWeb_InvalidRedirectURI(t *testing.T) {
	cfg := newTestConfig(t)
	for _, bad := range []string{"javascript:alert(1)", "ftp://x/cb", "http://", "not a url"} {
		req := cfg.ToSafeWeb()
		req.Feishu.OAuthRedirectURI = bad
		req.Feishu.MyUserName = "不应保存"
		if err := cfg.UpdateFromWeb(req); err == nil {
			t.Errorf("非法回调地址 %q 应被拒绝", bad)
		}
		if cfg.Snapshot().Feishu.MyUserName == "不应保存" {
			t.Errorf("校验失败时不应修改任何字段")
		}
	}
	req := cfg.ToSafeWeb()
	req.Feishu.OAuthRedirectURI = "  https://example.com/api/feishu/oauth/callback "
	if err := cfg.UpdateFromWeb(req); err != nil {
		t.Fatalf("合法回调地址被拒绝: %v", err)
	}
	if got := cfg.Snapshot().Feishu.OAuthRedirectURI; got != "https://example.com/api/feishu/oauth/callback" {
		t.Errorf("回调地址未去空白: %q", got)
	}
}

func TestSave_DoesNotPersistEnvSecret(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.overrideStr("feishu.app_secret", "secret-from-env")
	if cfg.Snapshot().Feishu.AppSecret != "secret-from-env" {
		t.Fatalf("环境变量覆盖未生效")
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	data, err := os.ReadFile(cfg.filePath)
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if strings.Contains(string(data), "secret-from-env") {
		t.Errorf("环境变量注入的密钥被写入了 YAML")
	}
	var onDisk AppConfig
	if err := yaml.Unmarshal(data, &onDisk); err != nil {
		t.Fatalf("解析写盘 YAML 失败: %v", err)
	}
	if onDisk.Feishu.AppSecret != "secret-with-*-star" {
		t.Errorf("写盘应保留原文件值")
	}
}

func TestMergeDeveloperProfile(t *testing.T) {
	old := model.DeveloperProfile{
		DeveloperName: "张三", EmployeeID: "E1",
		Server:    model.ServerProfile{Host: "10.0.0.1", Port: 22, Username: "u", Password: "pwd", SSHKey: "key", WorkDir: "/w"},
		Git:       model.GitProfile{RepoURL: "https://g/x.git", Username: "gu", Token: "tok", Branch: "main"},
		CustomEnv: map[string]string{"A": "1", "B": "2"},
	}
	req := model.DeveloperProfile{
		Server:    model.ServerProfile{Host: " 10.9.9.9 ", Password: MaskedValue},
		Git:       model.GitProfile{Token: ""},
		CustomEnv: map[string]string{"A": MaskedValue, "C": "3"},
	}
	got := MergeDeveloperProfile(old, req)

	if got.Server.Host != "10.9.9.9" {
		t.Errorf("host 应去空白后覆盖: %q", got.Server.Host)
	}
	if got.Server.Port != 22 || got.Server.Username != "u" || got.Server.WorkDir != "/w" || got.DeveloperName != "张三" || got.EmployeeID != "E1" {
		t.Errorf("未提交的字段不应被清空: %+v", got)
	}
	if got.Server.Password != "pwd" || got.Server.SSHKey != "key" || got.Git.Token != "tok" {
		t.Errorf("掩码 / 空值提交后，密码、私钥、Token 不应被修改: %+v", got)
	}
	if got.CustomEnv["A"] != "1" || got.CustomEnv["C"] != "3" || len(got.CustomEnv) != 2 {
		t.Errorf("CustomEnv：掩码键保留原值、新键写入、未提交的键移除，实际 %v", got.CustomEnv)
	}

	// 真实的新密码要生效
	req.Server.Password = "new-pwd"
	req.Git.Token = "new-tok"
	got2 := MergeDeveloperProfile(old, req)
	if got2.Server.Password != "new-pwd" || got2.Git.Token != "new-tok" {
		t.Errorf("新密码 / Token 应生效: %+v", got2)
	}

	// 纯函数：不改入参，结果不与入参共享 map
	if old.Server.Host != "10.0.0.1" || old.CustomEnv["B"] != "2" {
		t.Errorf("入参被修改: %+v", old)
	}
	old.CustomEnv["A"] = "changed"
	if got.CustomEnv["A"] != "1" {
		t.Errorf("结果与入参共享了 CustomEnv")
	}

	// 没有端口时补 22；提交了 CustomEnv=nil 表示不动
	if p := MergeDeveloperProfile(model.DeveloperProfile{}, model.DeveloperProfile{}).Server.Port; p != 22 {
		t.Errorf("空画像合并后端口应为 22，实际 %d", p)
	}
	keep := MergeDeveloperProfile(old, model.DeveloperProfile{})
	if keep.CustomEnv["B"] != "2" {
		t.Errorf("未提交 CustomEnv 时应保持不变: %v", keep.CustomEnv)
	}
}

func TestMaskDeveloperProfile(t *testing.T) {
	dev := model.DeveloperProfile{
		Server:    model.ServerProfile{Password: "pwd", SSHKey: "", Host: "h"},
		Git:       model.GitProfile{Token: "tok"},
		CustomEnv: map[string]string{"A": "1"},
	}
	m := MaskDeveloperProfile(dev)
	if m.Server.Password != MaskedValue || m.Git.Token != MaskedValue || m.CustomEnv["A"] != MaskedValue {
		t.Errorf("密码 / Token / 环境变量值应打码: %+v", m)
	}
	if m.Server.SSHKey != "" {
		t.Errorf("本来为空的私钥不应显示成掩码: %q", m.Server.SSHKey)
	}
	if m.Server.Host != "h" {
		t.Errorf("非敏感字段应原样保留")
	}
	if dev.Server.Password != "pwd" || dev.CustomEnv["A"] != "1" {
		t.Errorf("打码不应改动入参")
	}
}

func TestSafeConfigForMember_TrimsTenantConfig(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Server.Addr = "0.0.0.0:8099"
	cfg.Server.DataDir = "/srv/data"
	cfg.Feishu.GroupChatID = "oc_secret_group"
	cfg.Feishu.BotUserID = "ou_bot"
	cfg.Feishu.GroupName = "协同群"
	full := cfg.ToSafeWeb()
	m := full.ForMember()

	if m.Feishu.AppID != "" || m.Feishu.AppSecret != "" || m.Feishu.GroupChatID != "" || m.Feishu.BotUserID != "" || m.Feishu.OAuthRedirectURI != "" || m.Feishu.BaseURL != "" {
		t.Errorf("成员不应拿到飞书应用 / 群 / 机器人 / 回调配置: %+v", m.Feishu)
	}
	if m.Bitable.AppToken != "" || m.Bitable.ViewID != "" || m.Bitable.CurrentUser != "" {
		t.Errorf("成员不应拿到多维表格 token / 视图 / 全局当前用户: %+v", m.Bitable)
	}
	if m.Server.Addr != "" || m.Server.DataDir != "" {
		t.Errorf("成员不应拿到监听地址与数据目录: %+v", m.Server)
	}
	if m.Bitable.TableID != "tbl_test" || m.Bitable.FieldMapping.Status != "开发状态" {
		t.Errorf("页面必需的字段应保留: %+v", m.Bitable)
	}
	if m.Feishu.GroupName != "协同群" {
		t.Errorf("群名称应保留: %q", m.Feishu.GroupName)
	}
	// 管理员看到的完整配置不受影响
	if full.Feishu.AppID != "cli_test" || full.Bitable.AppToken != "app_token_test" || full.Server.Addr != "0.0.0.0:8099" {
		t.Errorf("ForMember 不应改动原值: %+v", full)
	}
}

func TestApplyDefaults_NoHardcodedSecret(t *testing.T) {
	var cfg AppConfig
	cfg.applyDefaults()
	if cfg.Feishu.AppSecret != "" {
		t.Errorf("app_secret 不应有硬编码默认值")
	}
	if cfg.Bitable.FieldMapping.Priority != "优先级" {
		t.Errorf("优先级默认映射应为「优先级」，实际 %q", cfg.Bitable.FieldMapping.Priority)
	}
}

func TestUpdateFromWebPreservesYAMLComments(t *testing.T) {
	cfg := newTestConfig(t)
	original := `# 项目配置
bitable: # 多维表格
  table_id: 'tbl_old' # 表标识
  field_mapping:
    # 映射说明
    title: '旧标题' # 显示字段
    project_specific: '保留'
extension:
  enabled: true # 扩展设置
`
	if err := os.WriteFile(cfg.filePath, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	req := cfg.ToSafeWeb()
	req.Bitable.TableID = "tbl_next"
	req.Bitable.FieldMapping.Title = "新标题"
	if err := cfg.UpdateFromWeb(req); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg.filePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 项目配置", "# 多维表格", "'tbl_next' # 表标识", "# 映射说明", "'新标题' # 显示字段", "project_specific: '保留'", "true # 扩展设置"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("配置保存后缺少 %q", want)
		}
	}
}

func TestBitableEnabledDefaultsAndExplicitFalse(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want bool
	}{
		{"bitable: {}\n", true},
		{"bitable:\n  enabled: false\n", false},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Snapshot().Bitable.Enabled; got != tc.want {
			t.Fatalf("enabled = %v, want %v for %q", got, tc.want, tc.yaml)
		}
	}
}

func TestFeishuEventWSEnvOverrideIsRuntimeOnly(t *testing.T) {
	for _, tc := range []struct {
		env       string
		persisted bool
		effective bool
	}{
		{"true", false, true},
		{"1", false, true},
		{"0", true, false},
	} {
		t.Run(tc.env, func(t *testing.T) {
			cfg := newTestConfig(t)
			cfg.Feishu.EventWSEnabled = tc.persisted
			if err := cfg.Save(); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FEISHU_EVENT_WS_ENABLED", tc.env)
			loaded, err := LoadConfig(cfg.filePath)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Snapshot().Feishu.EventWSEnabled != tc.effective || !loaded.IsEnvOverridden("feishu.event_ws_enabled") {
				t.Fatal("运行时开关未被环境变量覆盖")
			}
			if err := loaded.Save(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(cfg.filePath)
			if err != nil {
				t.Fatal(err)
			}
			var disk AppConfig
			if err := yaml.Unmarshal(raw, &disk); err != nil {
				t.Fatal(err)
			}
			if disk.Feishu.EventWSEnabled != tc.persisted {
				t.Fatal("环境变量覆盖值写入了配置文件")
			}
		})
	}
}
