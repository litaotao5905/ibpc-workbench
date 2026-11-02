package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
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
	if snap.Developer.Server.Password != "pwd" || snap.Developer.Git.Token != "tok" {
		t.Errorf("掩码提交后开发机密码/Git Token 被修改")
	}
	if snap.Developer.CustomEnv["A"] != "1" || snap.Developer.CustomEnv["C"] != "3" {
		t.Errorf("CustomEnv 合并异常: %v", snap.Developer.CustomEnv)
	}
	if _, ok := snap.Developer.CustomEnv["B"]; ok {
		t.Errorf("CustomEnv 中前端删除的键应被移除")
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

func TestUpdatePersonalFromWebLeavesTenant(t *testing.T) {
	cfg := newTestConfig(t)
	dev := cfg.Snapshot().Developer
	dev.Server.Host = "10.9.9.9"
	dev.Server.Password = MaskedValue
	if err := cfg.UpdatePersonalFromWeb(dev); err != nil {
		t.Fatal(err)
	}
	snap := cfg.Snapshot()
	if snap.Feishu.AppID != "cli_test" || snap.Feishu.AppSecret != "secret-with-*-star" {
		t.Fatalf("飞书应用配置被改动: %+v", snap.Feishu)
	}
	if snap.Bitable.AppToken != "app_token_test" || snap.Bitable.TableID != "tbl_test" {
		t.Fatalf("多维表格配置被改动: %+v", snap.Bitable)
	}
	if snap.Developer.Server.Host != "10.9.9.9" {
		t.Fatalf("开发机地址未更新: %s", snap.Developer.Server.Host)
	}
	if snap.Developer.Server.Password != "pwd" {
		t.Fatal("掩码密码不应改掉原值")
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
