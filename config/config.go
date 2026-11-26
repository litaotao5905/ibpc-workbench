package config

import (
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	EventWSEnabled bool   `yaml:"event_ws_enabled" json:"event_ws_enabled"`
	AppID          string `yaml:"app_id" json:"app_id"`
	AppSecret      string `yaml:"app_secret" json:"app_secret"`
	BaseURL        string `yaml:"base_url" json:"base_url"`
	GroupChatID    string `yaml:"group_chat_id" json:"group_chat_id"`
	GroupName      string `yaml:"group_name" json:"group_name"`
	BotUserID      string `yaml:"bot_user_id" json:"bot_user_id"`
	BotName        string `yaml:"bot_name" json:"bot_name"`
	MyUserName     string `yaml:"my_user_name" json:"my_user_name"`
	MyUserID       string `yaml:"my_user_id" json:"my_user_id"`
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
	Parent      string `yaml:"parent" json:"parent"` // 父记录（自关联字段），用于开发清单树形展示
	Sort        string `yaml:"sort" json:"sort"`     // 排序（数字字段），开发清单显示顺序，工作台拖动调整后回写
}

type BitableConfig struct {
	Enabled      bool         `yaml:"enabled" json:"enabled"`
	AppToken     string       `yaml:"app_token" json:"app_token"`
	TableID      string       `yaml:"table_id" json:"table_id"`
	ViewID       string       `yaml:"view_id" json:"view_id"`
	CurrentUser  string       `yaml:"current_user" json:"current_user"`
	FieldMapping FieldMapping `yaml:"field_mapping" json:"field_mapping"`
	// TaskTable 「开发任务」表（会话 ↔ 开发项多对多，与工作台双向同步），可选
	TaskTable TaskTableConfig `yaml:"task_table,omitempty" json:"task_table"`
}

// TaskTableConfig 「开发任务」表配置。表与开发清单在同一个多维表格 app 里；
// TableID 为空时按 TableName 查找，找不到表则整块功能关闭（只记一条日志）。字段名为空时用默认值。
type TaskTableConfig struct {
	TableID   string `yaml:"table_id,omitempty" json:"table_id"`     // tbl 开头的表 ID（可选）
	TableName string `yaml:"table_name,omitempty" json:"table_name"` // 表名，默认「开发任务」
	Disabled  bool   `yaml:"disabled,omitempty" json:"disabled"`     // 关闭同步
	// 字段名
	TitleField    string `yaml:"title_field,omitempty" json:"title_field"`         // 任务名称（会话标题），默认「任务名称」
	LinksField    string `yaml:"links_field,omitempty" json:"links_field"`         // 关联开发项（双向关联→开发清单），默认「关联开发项」
	TopicURLField string `yaml:"topic_url_field,omitempty" json:"topic_url_field"` // 话题链接（超链接），默认「话题链接」
	CreatorField  string `yaml:"creator_field,omitempty" json:"creator_field"`     // 发起人（文本），默认「发起人」
	ConvIDField   string `yaml:"conv_id_field,omitempty" json:"conv_id_field"`     // 会话ID（文本），默认「会话ID」
}

// WithDefaults 返回补齐默认表名与字段名的副本
func (t TaskTableConfig) WithDefaults() TaskTableConfig {
	def := func(v *string, d string) {
		if strings.TrimSpace(*v) == "" {
			*v = d
		} else {
			*v = strings.TrimSpace(*v)
		}
	}
	def(&t.TableName, "开发任务")
	def(&t.TitleField, "任务名称")
	def(&t.LinksField, "关联开发项")
	def(&t.TopicURLField, "话题链接")
	def(&t.CreatorField, "发起人")
	def(&t.ConvIDField, "会话ID")
	t.TableID = strings.TrimSpace(t.TableID)
	return t
}

// envOverride 记录被环境变量 / 启动参数覆盖的字段：写盘时若内存值仍等于覆盖值，则写回原文件值
type envOverride struct {
	fileVal string
	envVal  string
}

type AppConfig struct {
	projectParent *AppConfig
	Server        ServerConfig  `yaml:"server" json:"server"`
	Feishu        FeishuConfig  `yaml:"feishu" json:"feishu"`
	Bitable       BitableConfig `yaml:"bitable" json:"bitable"`
	// Developer 已废弃，仅为兼容旧版 config.yaml 的解析而保留，运行时不再读写。
	// 开发者画像（开发机 / Git）按人保存在 store 里；旧文件里残留的 developer 段含有密码和 Token，请手动删除。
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

	// Older configurations omit enabled and have always synchronized by default.
	cfg := AppConfig{Bitable: BitableConfig{Enabled: true}}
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

	// 字段默认映射 (以飞书「开发清单」为基准)
	fm := &c.Bitable.FieldMapping
	// 编号（Code）与排序（Sort）不给默认值：为空 = 动态序号 / 不启用拖动排序回写。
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
	if fm.Parent == "" {
		fm.Parent = "父记录"
	}
	if fm.Module == "" {
		fm.Module = "功能菜单"
	}

	// 注意：不再给 Developer 填任何默认值。开发机 / Git 画像按人保存，每个人首次使用时自己填写。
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

const eventWSEnabledKey = "feishu.event_ws_enabled"

func (c *AppConfig) applyEnv() {
	if enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("FEISHU_EVENT_WS_ENABLED"))); err == nil {
		if c.overrides == nil {
			c.overrides = make(map[string]envOverride)
		}
		c.overrides[eventWSEnabledKey] = envOverride{
			fileVal: strconv.FormatBool(c.Feishu.EventWSEnabled),
			envVal:  strconv.FormatBool(enabled),
		}
		c.Feishu.EventWSEnabled = enabled
	}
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
	out := c.copyLocked()
	if c.projectParent != nil {
		parent := c.projectParent.Feishu
		out.Feishu.AppID, out.Feishu.AppSecret, out.Feishu.BaseURL = parent.AppID, parent.AppSecret, parent.BaseURL
		out.Feishu.OAuthRedirectURI = parent.OAuthRedirectURI
	}
	return out
}

// NewProjectConfig shares the system application's identity with a project-specific data source.
func NewProjectConfig(parent *AppConfig, dataDir, groupID, groupName string, bitable BitableConfig) *AppConfig {
	out := parent.Snapshot()
	out.projectParent = parent
	out.Server.DataDir = dataDir
	out.Feishu.GroupChatID, out.Feishu.GroupName = groupID, groupName
	out.Feishu.MyUserName, out.Feishu.MyUserID = "", ""
	out.Bitable = bitable
	return &out
}

func (c *AppConfig) UpdateSystemFromWeb(feishu FeishuConfig) error {
	uri, err := validateRedirectURI(feishu.OAuthRedirectURI)
	if err != nil {
		return err
	}
	cfgMu.Lock()
	defer cfgMu.Unlock()
	old := c.Feishu
	setIfNonEmpty(&c.Feishu.AppID, feishu.AppID)
	setIfNonEmpty(&c.Feishu.BaseURL, feishu.BaseURL)
	if !isUnchangedSecret(feishu.AppSecret) {
		c.Feishu.AppSecret = feishu.AppSecret
	}
	c.Feishu.OAuthRedirectURI = uri
	if err := c.saveLocked(); err != nil {
		c.Feishu = old
		return err
	}
	return nil
}

func (c *AppConfig) ApplyProjectSettings(groupID, groupName string, bitable BitableConfig) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	c.Feishu.GroupChatID, c.Feishu.GroupName = groupID, groupName
	c.Bitable = bitable
}

// marshalForDiskLocked 序列化写盘内容：被环境变量覆盖且未经网页修改的字段写回原文件值
func (c *AppConfig) marshalForDiskLocked() ([]byte, error) {
	out := c.copyLocked()
	for key, ov := range c.overrides {
		if key == eventWSEnabledKey && strconv.FormatBool(out.Feishu.EventWSEnabled) == ov.envVal {
			out.Feishu.EventWSEnabled = ov.fileVal == "true"
		}
		if p := out.strField(key); p != nil && *p == ov.envVal {
			*p = ov.fileVal
		}
	}
	if c.mockOverridden && out.Server.Mock {
		out.Server.Mock = c.mockFileVal
	}
	var updated yaml.Node
	if err := updated.Encode(&out); err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	raw, err := os.ReadFile(c.filePath)
	if os.IsNotExist(err) {
		return yaml.Marshal(&updated)
	}
	if err != nil {
		return nil, fmt.Errorf("读取原有配置失败: %w", err)
	}
	var original yaml.Node
	if err := yaml.Unmarshal(raw, &original); err != nil {
		return nil, fmt.Errorf("解析原有配置失败: %w", err)
	}
	if len(original.Content) == 0 || original.Content[0].Kind != yaml.MappingNode {
		return yaml.Marshal(&updated)
	}
	mergeConfigYAML(original.Content[0], &updated)
	return yaml.Marshal(&original)
}

// mergeConfigYAML updates recognized configuration keys in the original document tree.
func mergeConfigYAML(existing, updated *yaml.Node) {
	if existing.Kind != yaml.MappingNode || updated.Kind != yaml.MappingNode {
		if existing.Kind == yaml.ScalarNode && updated.Kind == yaml.ScalarNode &&
			existing.Tag == updated.Tag && existing.Value == updated.Value {
			return
		}
		replacement := *updated
		replacement.HeadComment, replacement.LineComment, replacement.FootComment =
			existing.HeadComment, existing.LineComment, existing.FootComment
		replacement.Anchor = existing.Anchor
		if existing.Kind == yaml.ScalarNode && updated.Kind == yaml.ScalarNode && existing.Tag == updated.Tag {
			replacement.Style = existing.Style
		}
		*existing = replacement
		return
	}
	indices := make(map[string]int, len(existing.Content)/2)
	for i := 0; i < len(existing.Content); i += 2 {
		indices[existing.Content[i].Value] = i + 1
	}
	for i := 0; i < len(updated.Content); i += 2 {
		key, value := updated.Content[i], updated.Content[i+1]
		if index, ok := indices[key.Value]; ok {
			mergeConfigYAML(existing.Content[index], value)
		} else {
			existing.Content = append(existing.Content, key, value)
		}
	}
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
	Server               ServerConfig           `json:"server"`
	Feishu               FeishuConfig           `json:"feishu"`
	Bitable              BitableConfig          `json:"bitable"`
	Developer            model.DeveloperProfile `json:"developer"`
	DevEnvironmentSource string                 `json:"dev_environment_source,omitempty"`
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

	return SafeConfigForWeb{
		Server:    snap.Server,
		Feishu:    snap.Feishu,
		Bitable:   snap.Bitable,
		Developer: MaskDeveloperProfile(snap.Developer),
	}
}

// MaskDeveloperProfile 返回密码 / 私钥 / Token / 环境变量值已打码的画像副本（供页面展示，不改动入参）
func MaskDeveloperProfile(dev model.DeveloperProfile) model.DeveloperProfile {
	dev.ConnectionNotes = nil
	dev.Server.Password = maskSecret(dev.Server.Password)
	dev.Server.SSHKey = maskSecret(dev.Server.SSHKey)
	dev.Server.Credentials = maskServerCredentials(dev.Server.Credentials)
	dev.Git.Token = maskSecret(dev.Git.Token)
	if dev.Repos != nil {
		repos := make([]model.GitProfile, len(dev.Repos))
		for i, r := range dev.Repos {
			r.Token = maskSecret(r.Token)
			repos[i] = r
		}
		dev.Repos = repos
	}
	if dev.CustomEnv != nil {
		masked := make(map[string]string, len(dev.CustomEnv))
		for k, v := range dev.CustomEnv {
			masked[k] = maskSecret(v)
		}
		dev.CustomEnv = masked
	}
	return dev
}

// MergeDeveloperProfile 把页面提交的画像合并进已保存的画像（纯函数，结果与入参不共享 map）。规则：
// 字符串字段去空白后非空才覆盖；端口大于 0 才覆盖；密码 / 私钥 / Token 为空或等于掩码视为未修改；
// CustomEnv 提交了才整体替换，值为掩码的键保留原值（原来没有该键则丢弃）。
func MergeDeveloperProfile(old, req model.DeveloperProfile) model.DeveloperProfile {
	out := old
	out.CustomEnv = maps.Clone(old.CustomEnv)
	if req.ConnectionNotes != nil {
		notes := strings.TrimSpace(*req.ConnectionNotes)
		out.ConnectionNotes = &notes
	}

	setIfNonEmpty(&out.DeveloperName, req.DeveloperName)
	setIfNonEmpty(&out.EmployeeID, req.EmployeeID)
	setIfNonEmpty(&out.FeishuOpenID, req.FeishuOpenID)
	setIfNonEmpty(&out.ParentField, req.ParentField)

	setIfNonEmpty(&out.Server.Host, req.Server.Host)
	if req.Server.Port > 0 {
		out.Server.Port = req.Server.Port
	}
	setIfNonEmpty(&out.Server.WorkDir, req.Server.WorkDir)
	mergeServerCredentials(&out.Server, old.Server, req.Server)

	out.Repos = append([]model.GitProfile(nil), old.Repos...)
	out.NormalizeRepos() // 旧版单仓库先迁移成列表
	if req.Repos != nil {
		// 页面提交了仓库列表：整体替换；Token 为空或掩码视为未修改，按 ID 取回原值
		oldByID := map[string]model.GitProfile{}
		for _, r := range out.Repos {
			oldByID[r.ID] = r
		}
		repos := make([]model.GitProfile, 0, len(req.Repos))
		for _, r := range req.Repos {
			if isUnchangedSecret(r.Token) {
				r.Token = ""
				if o, ok := oldByID[strings.TrimSpace(r.ID)]; ok {
					r.Token = o.Token
				}
			}
			repos = append(repos, r)
		}
		out.Repos = repos
		out.Git = model.GitProfile{}
	} else {
		// 旧版页面 / 接口只提交单个 Git：合并进默认仓库
		g := out.Git
		setIfNonEmpty(&g.RepoURL, req.Git.RepoURL)
		setIfNonEmpty(&g.Username, req.Git.Username)
		setIfNonEmpty(&g.Branch, req.Git.Branch)
		if !isUnchangedSecret(req.Git.Token) {
			g.Token = req.Git.Token
		}
		replaced := false
		for i := range out.Repos {
			if out.Repos[i].Default {
				out.Repos[i] = g
				replaced = true
			}
		}
		if !replaced {
			out.Git = g
		}
	}
	out.NormalizeRepos()

	if req.CustomEnv != nil {
		merged := make(map[string]string, len(req.CustomEnv))
		for k, v := range req.CustomEnv {
			if v == MaskedValue {
				if o, ok := old.CustomEnv[k]; ok {
					merged[k] = o
				}
				continue
			}
			merged[k] = v
		}
		out.CustomEnv = merged
	}
	if out.Server.Port == 0 {
		out.Server.Port = 22
	}
	return out
}

// ForMember 返回面向普通成员的裁剪版本：只保留页面必需的非敏感字段。
// 飞书应用 / 群 / 机器人 / 回调地址、多维表格 app_token 与视图、监听地址与数据目录都属于租户配置，成员不需要，也不该拿到。
// developer 原样保留（调用方应换成登录人自己的画像）。
func (c SafeConfigForWeb) ForMember() SafeConfigForWeb {
	var out SafeConfigForWeb
	out.Server.Mock = c.Server.Mock
	out.Feishu.GroupName = c.Feishu.GroupName
	out.Feishu.BotName = c.Feishu.BotName
	out.Bitable.Enabled = c.Bitable.Enabled
	out.Bitable.TableID = c.Bitable.TableID
	out.Bitable.FieldMapping = c.Bitable.FieldMapping
	out.Developer = c.Developer
	out.DevEnvironmentSource = c.DevEnvironmentSource
	return out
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
	c.Bitable.Enabled = req.Bitable.Enabled
	setIfNonEmpty(&c.Bitable.AppToken, req.Bitable.AppToken)
	setIfNonEmpty(&c.Bitable.TableID, req.Bitable.TableID)
	setIfNonEmpty(&c.Bitable.ViewID, req.Bitable.ViewID)
	setIfNonEmpty(&c.Bitable.CurrentUser, req.Bitable.CurrentUser)
	fm, rfm := &c.Bitable.FieldMapping, req.Bitable.FieldMapping
	setOrClear(&fm.Code, rfm.Code)
	setIfNonEmpty(&fm.Title, rfm.Title)
	setIfNonEmpty(&fm.Description, rfm.Description)
	setIfNonEmpty(&fm.Status, rfm.Status)
	setIfNonEmpty(&fm.Priority, rfm.Priority)
	setIfNonEmpty(&fm.Assignee, rfm.Assignee)
	setIfNonEmpty(&fm.Deadline, rfm.Deadline)
	setIfNonEmpty(&fm.Module, rfm.Module)
	setIfNonEmpty(&fm.Parent, rfm.Parent)
	setOrClear(&fm.Sort, rfm.Sort)

	// 注意：开发者画像（开发机 / Git）按人保存在 store 里，不再经由这里写入全局配置。

	c.applyDefaults()

	if err := c.saveLocked(); err != nil {
		// 写盘失败则回滚内存修改，保持内存与文件一致
		c.Server, c.Feishu, c.Bitable, c.Developer = backup.Server, backup.Feishu, backup.Bitable, backup.Developer
		return err
	}
	return nil
}

// setOrClear 与 setIfNonEmpty 相同，但传入 "-" 表示清空该项（编号、排序字段允许为空）
func setOrClear(dst *string, v string) {
	v = strings.TrimSpace(v)
	switch v {
	case "":
		return
	case "-":
		*dst = ""
	default:
		*dst = v
	}
}

// SplitCols 把字段映射里「A,B」形式的多列配置拆成列名列表（逗号、顿号、分号均可，去空白去重）
func SplitCols(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' }) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
