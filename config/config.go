package config

import (
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"ibpc-workbench/model"
)

// DefaultOAuthRedirectURI 默认的飞书 OAuth 回调地址（与开放平台登记值保持一致）
const DefaultOAuthRedirectURI = "http://127.0.0.1:8099/api/feishu/oauth/callback"

// MaskedValue 前端展示密钥字段时统一使用的掩码；提交该值（或空值）表示“未修改”
const MaskedValue = "******"

// cfgMu 保护所有 AppConfig 实例的读写。
// 使用包级锁而不是结构体内的 sync.RWMutex，是为了让 Snapshot() 返回的 AppConfig 值可以被安全复制（go vet copylocks）。
var cfgMu sync.RWMutex

type ServerConfig struct {
	Addr    string `yaml:"addr" json:"addr"`
	DataDir string `yaml:"data_dir" json:"data_dir"`
	Mock    bool   `yaml:"mock" json:"mock"`
}

type FeishuConfig struct {
	AppID       string `yaml:"app_id" json:"app_id"`
	AppSecret   string `yaml:"app_secret" json:"app_secret"`
	BaseURL     string `yaml:"base_url" json:"base_url"`
	GroupChatID string `yaml:"group_chat_id" json:"group_chat_id"`
	GroupName   string `yaml:"group_name" json:"group_name"`
	BotUserID   string `yaml:"bot_user_id" json:"bot_user_id"`
	BotName     string `yaml:"bot_name" json:"bot_name"`
	MyUserName  string `yaml:"my_user_name" json:"my_user_name"`
	MyUserID    string `yaml:"my_user_id" json:"my_user_id"`
	// OAuthRedirectURI 飞书网页授权回调地址，必须与开放平台「安全设置 → 重定向 URL」逐字一致
	OAuthRedirectURI string `yaml:"oauth_redirect_uri" json:"oauth_redirect_uri"`
}

type FieldMapping struct {
	Code        string `yaml:"code" json:"code"`
	Title       string `yaml:"title" json:"title"`
	Description string `yaml:"description" json:"description"`
	Status      string `yaml:"status" json:"status"`
	Priority    string `yaml:"priority" json:"priority"`
	Assignee    string `yaml:"assignee" json:"assignee"`
	Deadline    string `yaml:"deadline" json:"deadline"`
	Module      string `yaml:"module" json:"module"`
}

type BitableConfig struct {
	Enabled      bool         `yaml:"enabled" json:"enabled"`
	AppToken     string       `yaml:"app_token" json:"app_token"`
	TableID      string       `yaml:"table_id" json:"table_id"`
	ViewID       string       `yaml:"view_id" json:"view_id"`
	CurrentUser  string       `yaml:"current_user" json:"current_user"`
	FieldMapping FieldMapping `yaml:"field_mapping" json:"field_mapping"`
}

// envOverride 记录被环境变量 / 启动参数覆盖的字段：写盘时若内存值仍等于覆盖值，则写回原文件值
type envOverride struct {
	fileVal string
	envVal  string
}

type AppConfig struct {
	Server    ServerConfig           `yaml:"server" json:"server"`
	Feishu    FeishuConfig           `yaml:"feishu" json:"feishu"`
	Bitable   BitableConfig          `yaml:"bitable" json:"bitable"`
	Developer model.DeveloperProfile `yaml:"developer" json:"developer"`

	filePath string `yaml:"-" json:"-"`

	// 环境变量 / 命令行覆盖记录（不落盘）
	overrides      map[string]envOverride `yaml:"-" json:"-"`
	mockOverridden bool                   `yaml:"-" json:"-"`
	mockFileVal    bool                   `yaml:"-" json:"-"`
}

// LoadConfig 从指定路径加载配置
func LoadConfig(path string) (*AppConfig, error) {
	if path == "" {
		path = "cfg/config.yaml"
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// 尝试读取 example
			if exData, exErr := os.ReadFile("config.example.yaml"); exErr == nil {
				data = exData
				if wErr := writeFileAtomic(path, exData, 0o600); wErr != nil {
					log.Printf("⚠️ 由示例生成配置文件 %s 失败: %v", path, wErr)
				}
			} else {
				return nil, fmt.Errorf("配置文件 %s 不存在且无法读取示例配置: %w", path, err)
			}
		} else {
			return nil, fmt.Errorf("读取配置文件失败: %w", err)
		}
	}

	var cfg AppConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML 配置文件失败: %w", err)
	}

	cfg.filePath = path
	cfg.applyDefaults()
	cfg.applyEnv()

	if isPlaceholderSecret(cfg.Feishu.AppSecret) {
		log.Printf("==================================================================")
		log.Printf("⚠️⚠️ 未配置 feishu.app_secret（可用环境变量 FEISHU_APP_SECRET）")
		log.Printf("⚠️⚠️ 应用身份（tenant_access_token）相关的飞书接口将无法调用")
		log.Printf("==================================================================")
	}

	return &cfg, nil
}

// isPlaceholderSecret 判断密钥是否为空或示例占位值（如全部为 x）
func isPlaceholderSecret(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	return strings.Trim(strings.ToLower(s), "x") == ""
}

func (c *AppConfig) applyDefaults() {
	if c.Server.Addr == "" {
		c.Server.Addr = "127.0.0.1:8099"
	}
	if c.Server.DataDir == "" {
		c.Server.DataDir = "data"
	}
	if c.Feishu.BaseURL == "" {
		c.Feishu.BaseURL = "https://open.feishu.cn"
	}
	if c.Feishu.OAuthRedirectURI == "" {
		c.Feishu.OAuthRedirectURI = DefaultOAuthRedirectURI
	}
	if c.Feishu.AppID == "" {
		c.Feishu.AppID = "cli_aaac5eb997f8dccb"
	}
	// 注意：app_secret 不再提供硬编码默认值，必须通过 config.yaml 或环境变量 FEISHU_APP_SECRET 配置
	if c.Feishu.GroupChatID == "" {
		c.Feishu.GroupChatID = "oc_e51eed226f2b9ff50eae48c6a8c53981"
	}
	if c.Feishu.GroupName == "" {
		c.Feishu.GroupName = "【百胜iBPC实施项目】呆呆鸟"
	}
	if c.Feishu.BotUserID == "" {
		c.Feishu.BotUserID = "ou_b57b7cff2d42fc926320f4b1337467e8"
	}
	if c.Feishu.BotName == "" {
		c.Feishu.BotName = "呆呆鸟"
	}

	// 多维表格固定封装配置
	if c.Bitable.AppToken == "" || c.Bitable.AppToken == "bascnAbCdEfGhIjKlMnOpQrStUv" {
		c.Bitable.AppToken = "LJ5rbQrLKa4cBBsLqElcDIgXn0f"
	}
	if c.Bitable.TableID == "" || c.Bitable.TableID == "tbl123456789" {
		c.Bitable.TableID = "开发清单"
	}

	// 字段默认映射 (以飞书「开发清单」为基准)
	fm := &c.Bitable.FieldMapping
	if fm.Code == "" {
		fm.Code = "序号"
	}
	if fm.Title == "" {
		fm.Title = "开发项描述"
	}
	if fm.Description == "" {
		fm.Description = "备注"
	}
	if fm.Status == "" {
		fm.Status = "开发状态"
	}
	if fm.Priority == "" {
		fm.Priority = "优先级"
	}
	if fm.Assignee == "" {
		fm.Assignee = "开发人员"
	}
	if fm.Deadline == "" {
		fm.Deadline = "开发完成时间"
	}
	if fm.Module == "" {
		fm.Module = "功能菜单"
	}

	// 开发者个人配置默认值
	if c.Developer.DeveloperName == "" {
		c.Developer.DeveloperName = c.Feishu.MyUserName
		if c.Developer.DeveloperName == "" {
			c.Developer.DeveloperName = "李涛涛"
		}
	}
	if c.Developer.Server.Port == 0 {
		c.Developer.Server.Port = 22
	}
	if c.Developer.Server.Host == "" {
		c.Developer.Server.Host = "192.168.1.120"
		c.Developer.Server.Username = "work"
		c.Developer.Server.WorkDir = "/home/work/workspace/ibpc-project"
	}
	if c.Developer.Git.RepoURL == "" {
		c.Developer.Git.RepoURL = "https://gitlab.example.com/ibpc/ibpc-core.git"
		c.Developer.Git.Branch = "feature/DEV-2026"
		c.Developer.Git.Username = "litaotao"
	}
}

// strField 返回可被环境变量覆盖的字符串字段指针（key 为 YAML 路径）
func (c *AppConfig) strField(key string) *string {
	switch key {
	case "server.addr":
		return &c.Server.Addr
	case "feishu.app_id":
		return &c.Feishu.AppID
	case "feishu.app_secret":
		return &c.Feishu.AppSecret
	case "feishu.oauth_redirect_uri":
		return &c.Feishu.OAuthRedirectURI
	case "feishu.group_chat_id":
		return &c.Feishu.GroupChatID
	case "bitable.app_token":
		return &c.Bitable.AppToken
	case "bitable.table_id":
		return &c.Bitable.TableID
	}
	return nil
}

// overrideStr 以覆盖值设置字段，并记下原文件值（写盘时还原）
func (c *AppConfig) overrideStr(key, val string) {
	p := c.strField(key)
	if p == nil {
		return
	}
	if c.overrides == nil {
		c.overrides = make(map[string]envOverride)
	}
	fileVal := *p
	if prev, ok := c.overrides[key]; ok {
		fileVal = prev.fileVal
	}
	c.overrides[key] = envOverride{fileVal: fileVal, envVal: val}
	*p = val
}

func (c *AppConfig) overrideMock(val bool) {
	if !c.mockOverridden {
		c.mockFileVal = c.Server.Mock
		c.mockOverridden = true
	}
	c.Server.Mock = val
}

func (c *AppConfig) applyEnv() {
	if env := os.Getenv("ADDR"); env != "" {
		c.overrideStr("server.addr", env)
	} else if env := os.Getenv("PORT"); env != "" {
		c.overrideStr("server.addr", "0.0.0.0:"+env)
	}
	if env := os.Getenv("FEISHU_APP_ID"); env != "" {
		c.overrideStr("feishu.app_id", env)
	}
	if env := os.Getenv("FEISHU_APP_SECRET"); env != "" {
		c.overrideStr("feishu.app_secret", env)
	}
	if env := os.Getenv("FEISHU_OAUTH_REDIRECT_URI"); env != "" {
		c.overrideStr("feishu.oauth_redirect_uri", env)
	}
	if env := os.Getenv("FEISHU_GROUP_CHAT_ID"); env != "" {
		c.overrideStr("feishu.group_chat_id", env)
	}
	if env := os.Getenv("BITABLE_APP_TOKEN"); env != "" {
		c.overrideStr("bitable.app_token", env)
	}
	if env := os.Getenv("BITABLE_TABLE_ID"); env != "" {
		c.overrideStr("bitable.table_id", env)
	}
	if env := os.Getenv("MOCK"); env == "1" || env == "true" {
		c.overrideMock(true)
	}
}

// ApplyRuntimeOverrides 应用命令行参数覆盖（-addr / -mock），覆盖值不会被写回配置文件
func (c *AppConfig) ApplyRuntimeOverrides(addr string, mock bool) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if addr != "" {
		c.overrideStr("server.addr", addr)
	}
	if mock {
		c.overrideMock(true)
	}
}

// IsEnvOverridden 字段（YAML 路径，如 "feishu.app_secret"）当前是否由环境变量/命令行覆盖
func (c *AppConfig) IsEnvOverridden(key string) bool {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	if key == "server.mock" {
		return c.mockOverridden
	}
	_, ok := c.overrides[key]
	return ok
}

// copyLocked 返回导出字段的深拷贝（调用方需持有 cfgMu 读锁或写锁）
func (c *AppConfig) copyLocked() AppConfig {
	dev := c.Developer
	dev.CustomEnv = maps.Clone(c.Developer.CustomEnv)
	return AppConfig{
		Server:    c.Server,
		Feishu:    c.Feishu,
		Bitable:   c.Bitable,
		Developer: dev,
	}
}

// Snapshot 返回当前配置的一致性值拷贝（读锁内复制，DeveloperProfile.CustomEnv 亦复制）。
// 返回值与原配置不共享任何可变数据，适合在轮询等高频路径中读取。
func (c *AppConfig) Snapshot() AppConfig {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return c.copyLocked()
}

// marshalForDiskLocked 序列化写盘内容：被环境变量覆盖且未经网页修改的字段写回原文件值
func (c *AppConfig) marshalForDiskLocked() ([]byte, error) {
	out := c.copyLocked()
	for key, ov := range c.overrides {
		if p := out.strField(key); p != nil && *p == ov.envVal {
			*p = ov.fileVal
		}
	}
	if c.mockOverridden && out.Server.Mock {
		out.Server.Mock = c.mockFileVal
	}
	data, err := yaml.Marshal(&out)
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	return data, nil
}

// Save 保存当前配置至文件（原子写，权限 0600，不写入环境变量注入的值）
func (c *AppConfig) Save() error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return c.saveLocked()
}

func (c *AppConfig) saveLocked() error {
	if c.filePath == "" {
		return fmt.Errorf("配置文件路径未设置，无法保存")
	}
	data, err := c.marshalForDiskLocked()
	if err != nil {
		return err
	}
	return writeFileAtomic(c.filePath, data, 0o600)
}

// writeFileAtomic 同目录临时文件 → Sync → Rename，保证不会写出半截文件
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("刷盘失败: %w", err)
	}
	if err := f.Chmod(perm); err != nil {
		return fmt.Errorf("设置文件权限失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		ok = true
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	ok = true
	return nil
}

// SafeConfigForWeb 返回给前端查看的安全配置（敏感密码/Token脱敏）
type SafeConfigForWeb struct {
	Server    ServerConfig           `json:"server"`
	Feishu    FeishuConfig           `json:"feishu"`
	Bitable   BitableConfig          `json:"bitable"`
	Developer model.DeveloperProfile `json:"developer"`
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	return MaskedValue
}

// isUnchangedSecret 请求中的密钥为空或等于固定掩码，视为“未修改”
func isUnchangedSecret(s string) bool {
	return s == "" || s == MaskedValue
}

func (c *AppConfig) ToSafeWeb() SafeConfigForWeb {
	cfgMu.RLock()
	defer cfgMu.RUnlock()

	snap := c.copyLocked()

	snap.Feishu.AppSecret = maskSecret(snap.Feishu.AppSecret)

	safeDev := snap.Developer
	safeDev.Server.Password = maskSecret(safeDev.Server.Password)
	safeDev.Server.SSHKey = maskSecret(safeDev.Server.SSHKey)
	safeDev.Git.Token = maskSecret(safeDev.Git.Token)
	if safeDev.CustomEnv != nil {
		masked := make(map[string]string, len(safeDev.CustomEnv))
		for k, v := range safeDev.CustomEnv {
			masked[k] = maskSecret(v)
		}
		safeDev.CustomEnv = masked
	}

	return SafeConfigForWeb{
		Server:    snap.Server,
		Feishu:    snap.Feishu,
		Bitable:   snap.Bitable,
		Developer: safeDev,
	}
}

// validateRedirectURI 校验 OAuth 回调地址：http/https 且 Host 非空
func validateRedirectURI(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	u, err := url.Parse(v)
	if err != nil {
		return "", fmt.Errorf("oauth_redirect_uri 不是合法 URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("oauth_redirect_uri 必须以 http:// 或 https:// 开头")
	}
	if u.Host == "" {
		return "", fmt.Errorf("oauth_redirect_uri 缺少主机名")
	}
	return v, nil
}

// setIfNonEmpty 请求值去空白后非空才覆盖
func setIfNonEmpty(dst *string, v string) {
	if v = strings.TrimSpace(v); v != "" {
		*dst = v
	}
}

// UpdateFromWeb 从前端更新配置：所有字段「请求非空才覆盖」，密钥字段为空或掩码视为未修改。
// 例外：server.mock 为布尔值，前端总会提交，按请求值设置。
func (c *AppConfig) UpdateFromWeb(req SafeConfigForWeb) error {
	// 先校验，校验失败不做任何修改
	redirectURI := ""
	if strings.TrimSpace(req.Feishu.OAuthRedirectURI) != "" {
		v, err := validateRedirectURI(req.Feishu.OAuthRedirectURI)
		if err != nil {
			return err
		}
		redirectURI = v
	}

	cfgMu.Lock()
	defer cfgMu.Unlock()

	backup := c.copyLocked()

	c.Server.Mock = req.Server.Mock
	setIfNonEmpty(&c.Server.Addr, req.Server.Addr)

	// 飞书
	setIfNonEmpty(&c.Feishu.AppID, req.Feishu.AppID)
	if !isUnchangedSecret(req.Feishu.AppSecret) {
		c.Feishu.AppSecret = req.Feishu.AppSecret
	}
	setIfNonEmpty(&c.Feishu.BaseURL, req.Feishu.BaseURL)
	setIfNonEmpty(&c.Feishu.GroupChatID, req.Feishu.GroupChatID)
	setIfNonEmpty(&c.Feishu.GroupName, req.Feishu.GroupName)
	setIfNonEmpty(&c.Feishu.BotUserID, req.Feishu.BotUserID)
	setIfNonEmpty(&c.Feishu.BotName, req.Feishu.BotName)
	setIfNonEmpty(&c.Feishu.MyUserName, req.Feishu.MyUserName)
	setIfNonEmpty(&c.Feishu.MyUserID, req.Feishu.MyUserID)
	if redirectURI != "" {
		c.Feishu.OAuthRedirectURI = redirectURI
	}

	// 多维表格：逐字段合并
	if req.Bitable.Enabled {
		c.Bitable.Enabled = true
	}
	setIfNonEmpty(&c.Bitable.AppToken, req.Bitable.AppToken)
	setIfNonEmpty(&c.Bitable.TableID, req.Bitable.TableID)
	setIfNonEmpty(&c.Bitable.ViewID, req.Bitable.ViewID)
	setIfNonEmpty(&c.Bitable.CurrentUser, req.Bitable.CurrentUser)
	fm, rfm := &c.Bitable.FieldMapping, req.Bitable.FieldMapping
	setIfNonEmpty(&fm.Code, rfm.Code)
	setIfNonEmpty(&fm.Title, rfm.Title)
	setIfNonEmpty(&fm.Description, rfm.Description)
	setIfNonEmpty(&fm.Status, rfm.Status)
	setIfNonEmpty(&fm.Priority, rfm.Priority)
	setIfNonEmpty(&fm.Assignee, rfm.Assignee)
	setIfNonEmpty(&fm.Deadline, rfm.Deadline)
	setIfNonEmpty(&fm.Module, rfm.Module)

	// 开发者个人配置（保留未修改的密码/Token）
	setIfNonEmpty(&c.Developer.DeveloperName, req.Developer.DeveloperName)
	setIfNonEmpty(&c.Developer.EmployeeID, req.Developer.EmployeeID)
	setIfNonEmpty(&c.Developer.FeishuOpenID, req.Developer.FeishuOpenID)

	setIfNonEmpty(&c.Developer.Server.Host, req.Developer.Server.Host)
	if req.Developer.Server.Port > 0 {
		c.Developer.Server.Port = req.Developer.Server.Port
	}
	setIfNonEmpty(&c.Developer.Server.Username, req.Developer.Server.Username)
	setIfNonEmpty(&c.Developer.Server.WorkDir, req.Developer.Server.WorkDir)
	if !isUnchangedSecret(req.Developer.Server.Password) {
		c.Developer.Server.Password = req.Developer.Server.Password
	}
	if !isUnchangedSecret(req.Developer.Server.SSHKey) {
		c.Developer.Server.SSHKey = req.Developer.Server.SSHKey
	}

	setIfNonEmpty(&c.Developer.Git.RepoURL, req.Developer.Git.RepoURL)
	setIfNonEmpty(&c.Developer.Git.Username, req.Developer.Git.Username)
	setIfNonEmpty(&c.Developer.Git.Branch, req.Developer.Git.Branch)
	if !isUnchangedSecret(req.Developer.Git.Token) {
		c.Developer.Git.Token = req.Developer.Git.Token
	}

	// 扩展环境变量：请求提交了 map 才整体替换；值为掩码的键保留原值
	if req.Developer.CustomEnv != nil {
		merged := make(map[string]string, len(req.Developer.CustomEnv))
		for k, v := range req.Developer.CustomEnv {
			if v == MaskedValue {
				if old, ok := c.Developer.CustomEnv[k]; ok {
					merged[k] = old
				}
				continue
			}
			merged[k] = v
		}
		c.Developer.CustomEnv = merged
	}

	c.applyDefaults()

	if err := c.saveLocked(); err != nil {
		// 写盘失败则回滚内存修改，保持内存与文件一致
		c.Server, c.Feishu, c.Bitable, c.Developer = backup.Server, backup.Feishu, backup.Bitable, backup.Developer
		return err
	}
	return nil
}

// UpdatePersonalFromWeb 只更新开发者个人画像（开发机 / Git）。
// 飞书应用、群、OAuth 回调、监听地址和多维表格等租户配置保持不变，供成员保存个人环境时使用。
func (c *AppConfig) UpdatePersonalFromWeb(dev model.DeveloperProfile) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()

	backup := c.copyLocked()

	setIfNonEmpty(&c.Developer.DeveloperName, dev.DeveloperName)
	setIfNonEmpty(&c.Developer.EmployeeID, dev.EmployeeID)
	setIfNonEmpty(&c.Developer.FeishuOpenID, dev.FeishuOpenID)

	setIfNonEmpty(&c.Developer.Server.Host, dev.Server.Host)
	if dev.Server.Port > 0 {
		c.Developer.Server.Port = dev.Server.Port
	}
	setIfNonEmpty(&c.Developer.Server.Username, dev.Server.Username)
	setIfNonEmpty(&c.Developer.Server.WorkDir, dev.Server.WorkDir)
	if !isUnchangedSecret(dev.Server.Password) {
		c.Developer.Server.Password = dev.Server.Password
	}
	if !isUnchangedSecret(dev.Server.SSHKey) {
		c.Developer.Server.SSHKey = dev.Server.SSHKey
	}

	setIfNonEmpty(&c.Developer.Git.RepoURL, dev.Git.RepoURL)
	setIfNonEmpty(&c.Developer.Git.Username, dev.Git.Username)
	setIfNonEmpty(&c.Developer.Git.Branch, dev.Git.Branch)
	if !isUnchangedSecret(dev.Git.Token) {
		c.Developer.Git.Token = dev.Git.Token
	}

	if dev.CustomEnv != nil {
		merged := make(map[string]string, len(dev.CustomEnv))
		for k, v := range dev.CustomEnv {
			if v == MaskedValue {
				if old, ok := c.Developer.CustomEnv[k]; ok {
					merged[k] = old
				}
				continue
			}
			merged[k] = v
		}
		c.Developer.CustomEnv = merged
	}

	c.applyDefaults()

	if err := c.saveLocked(); err != nil {
		c.Server, c.Feishu, c.Bitable, c.Developer = backup.Server, backup.Feishu, backup.Bitable, backup.Developer
		return err
	}
	return nil
}
