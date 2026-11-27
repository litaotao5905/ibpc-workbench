package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// TaskStatus 开发任务状态枚举
type TaskStatus string

const (
	StatusPending    TaskStatus = "pending"     // 待开始 / 待认领
	StatusInProgress TaskStatus = "in_progress" // 进行中
	StatusReview     TaskStatus = "review"      // 联调 / 评审中
	StatusDone       TaskStatus = "done"        // 已完成
	StatusBlocked    TaskStatus = "blocked"     // 已挂起 / 阻塞
)

// BitableField 飞书多维表格动态列字段元数据
type BitableField struct {
	FieldID   string            `json:"field_id"`
	FieldName string            `json:"field_name"`
	Type      int               `json:"type"`
	UIType    string            `json:"ui_type,omitempty"`
	IsPrimary bool              `json:"is_primary"`
	Multiple  *bool             `json:"multiple,omitempty"`
	Options   []string          `json:"options,omitempty"` // 单选/多选的选项名（同步时写入，页面读取不再打飞书）
	OptionIDs map[string]string `json:"option_ids,omitempty"`
}

// ServerProfile 个人专属开发机配置
type ServerProfile struct {
	Host        string             `yaml:"host" json:"host"`                         // 主机IP或内网域名
	Port        int                `yaml:"port" json:"port"`                         // SSH端口 (默认 22)
	Username    string             `yaml:"username" json:"username"`                 // SSH 登录用户名
	Password    string             `yaml:"password" json:"password"`                 // 登录密码 (仅通过私密云文档授权呆呆鸟)
	SSHKey      string             `yaml:"ssh_key" json:"ssh_key"`                   // 私钥路径或内容
	Credentials []ServerCredential `yaml:"credentials,omitempty" json:"credentials"` // nil 表示旧版单账号配置
	WorkDir     string             `yaml:"work_dir" json:"work_dir"`                 // 远程工作根目录
}

// GitProfile 个人代码仓账号与鉴权配置（一个仓库一份）
type GitProfile struct {
	ID       string `yaml:"id,omitempty" json:"id,omitempty"`           // 仓库条目 ID（服务端生成，用于保存时匹配原 Token）
	Name     string `yaml:"name,omitempty" json:"name,omitempty"`       // 仓库显示名（如 后端 / 前端），只有它会出现在群话题里
	Default  bool   `yaml:"default,omitempty" json:"default,omitempty"` // 是否默认仓库（有且仅有一个）
	RepoURL  string `yaml:"repo_url" json:"repo_url"`                   // Git 仓库地址
	Username string `yaml:"username" json:"username"`                   // Git 账号
	Token    string `yaml:"token" json:"token"`                         // Git 访问凭据 (Token/密码)
	Branch   string `yaml:"branch" json:"branch"`                       // 目标开发分支
}

// DeveloperProfile 个人开发全局环境画像
type DeveloperProfile struct {
	DeveloperName   string            `yaml:"developer_name" json:"developer_name"` // 开发者姓名 (如 李涛涛)
	EmployeeID      string            `yaml:"employee_id" json:"employee_id"`       // 员工工号/邮箱
	FeishuOpenID    string            `yaml:"feishu_open_id" json:"feishu_open_id"` // 飞书 OpenID
	Server          ServerProfile     `yaml:"server" json:"server"`                 // 专属开发机
	Git             GitProfile        `yaml:"git" json:"git"`                       // 默认仓库（兼容旧版单仓库，始终与 Repos 中的默认项一致）
	Repos           []GitProfile      `yaml:"repos" json:"repos"`                   // 全部 Git 仓库（可多个，其中一个为默认）
	ConnectionNotes *string           `yaml:"-" json:"connection_notes,omitempty"`
	CustomEnv       map[string]string `yaml:"custom_env" json:"custom_env"`     // 扩展环境变量
	ParentField     string            `yaml:"parent_field" json:"parent_field"` // 开发清单「按父子项分组」所用的自关联字段名（空=默认「父记录 6」，页面处理）
}

// IsEmpty 开发机与 Git 都还没填写（用来拦住「附带开发环境」生成一份空文档）
func (p DeveloperProfile) IsEmpty() bool {
	if p.ConnectionNotes != nil && strings.TrimSpace(*p.ConnectionNotes) != "" {
		return false
	}
	if strings.TrimSpace(p.Server.Host) != "" || strings.TrimSpace(p.Git.RepoURL) != "" {
		return false
	}
	for _, r := range p.Repos {
		if strings.TrimSpace(r.RepoURL) != "" {
			return false
		}
	}
	return true
}

// IsBlank 仓库条目是否完全没填（保存时丢弃）
func (g GitProfile) IsBlank() bool {
	return strings.TrimSpace(g.Name) == "" && strings.TrimSpace(g.RepoURL) == "" &&
		strings.TrimSpace(g.Username) == "" && strings.TrimSpace(g.Token) == "" && strings.TrimSpace(g.Branch) == ""
}

// DisplayName 仓库显示名：没填名称时取仓库地址最后一段（去掉 .git）
func (g GitProfile) DisplayName() string {
	if n := strings.TrimSpace(g.Name); n != "" {
		return n
	}
	u := strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(g.RepoURL), "/"), ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	if u == "" {
		return "未命名仓库"
	}
	return u
}

// NormalizeRepos 整理仓库列表（原地修改）：
//   - 旧版只有单个 Git 时迁移为列表第一项并设为默认；
//   - 丢弃空条目、补齐 ID、保证有且仅有一个默认（没有则取第一个）；
//   - Git 字段同步为默认仓库（没有仓库则清空），供旧逻辑继续使用。
func (p *DeveloperProfile) NormalizeRepos() {
	if len(p.Repos) == 0 && !p.Git.IsBlank() {
		g := p.Git
		g.Default = true
		p.Repos = []GitProfile{g}
	}
	out := make([]GitProfile, 0, len(p.Repos))
	used := map[string]bool{}
	for _, r := range p.Repos {
		if r.IsBlank() {
			continue
		}
		r.ID = strings.TrimSpace(r.ID)
		r.Name = strings.TrimSpace(r.Name)
		r.RepoURL = strings.TrimSpace(r.RepoURL)
		r.Username = strings.TrimSpace(r.Username)
		r.Branch = strings.TrimSpace(r.Branch)
		if r.ID == "" || used[r.ID] {
			r.ID = ""
		}
		out = append(out, r)
		if r.ID != "" {
			used[r.ID] = true
		}
	}
	next := 1
	for i := range out {
		if out[i].ID != "" {
			continue
		}
		for used[fmt.Sprintf("repo-%d", next)] {
			next++
		}
		out[i].ID = fmt.Sprintf("repo-%d", next)
		used[out[i].ID] = true
	}
	def := -1
	for i := range out {
		if out[i].Default && def < 0 {
			def = i
		}
		out[i].Default = false
	}
	if def < 0 && len(out) > 0 {
		def = 0
	}
	if def >= 0 {
		out[def].Default = true
		p.Git = out[def]
	} else {
		p.Git = GitProfile{}
	}
	if len(out) == 0 {
		out = nil
	}
	p.Repos = out
}

// RepoByID 按 ID 查仓库（未找到返回 nil）
func (p DeveloperProfile) RepoByID(id string) *GitProfile {
	for i := range p.Repos {
		if p.Repos[i].ID == id {
			r := p.Repos[i]
			return &r
		}
	}
	return nil
}

// UserProfileInfo 项目人员信息 (姓名、飞书 Open ID、头像 URL 等)
type UserProfileInfo struct {
	Name      string `json:"name"`
	OpenID    string `json:"open_id,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Role      string `json:"role,omitempty"`
	Email     string `json:"email,omitempty"`
	Mobile    string `json:"mobile,omitempty"`
}

// AssigneeUser 任务责任人详情（包含真实飞书头像）
type AssigneeUser struct {
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url,omitempty"`
	OpenID    string `json:"open_id,omitempty"`
}

// Task 表示一个 iBPC 开发任务（包含标准归一化字段与飞书多维表格全部动态原生列）
type Task struct {
	ID                string                 `json:"id"`                         // 任务内部唯一标识
	Code              string                 `json:"code"`                       // 开发编号 (如 DEV-003)
	Title             string                 `json:"title"`                      // 任务名称 / 开发项描述
	Description       string                 `json:"description"`                // 详细说明 / 备注
	Status            TaskStatus             `json:"status"`                     // 当前开发状态
	Progress          int                    `json:"progress"`                   // 开发进度百分比 (0-100)
	Priority          string                 `json:"priority"`                   // 优先级 (P0, P1, P2, P3)
	Assignee          string                 `json:"assignee"`                   // 责任人 / 负责人 (姓名)
	AssigneeID        string                 `json:"assignee_id"`                // 负责人飞书 Open ID (可选)
	AssigneeUsers     []AssigneeUser         `json:"assignee_users,omitempty"`   // 责任人详情（含飞书头像）
	StartDate         string                 `json:"start_date,omitempty"`       // 开始日期 (如 2026-11-16)
	Deadline          string                 `json:"deadline"`                   // 结束日期 / 交付截止时间 (如 2026-11-27)
	Module            string                 `json:"module"`                     // 归属模块 (如 我的蓝筹)
	FSDocURL          string                 `json:"fs_doc_url,omitempty"`       // FS功能规格/方案设计文档链接
	FSDocName         string                 `json:"fs_doc_name,omitempty"`      // FS功能说明书文档名称
	BitableRecordID   string                 `json:"bitable_record_id"`          // 飞书多维表格关联 record_id
	SortOrder         float64                `json:"sort_order,omitempty"`       // 显示顺序（多维表格「排序」数字字段，同一父项内升序；0=未设置）
	SeqNo             int                    `json:"seq_no,omitempty"`           // 序号：配置了编号字段时为表内「序号」（仅用于首次分配工作台编号）；未配置编号字段（动态序号）时为记录在多维表格中的先后位置（1 起）
	CodeHidden        bool                   `json:"code_hidden,omitempty"`      // 动态序号模式：Code 只是内部稳定标识（取 record_id 尾部），界面显示 #SeqNo，发飞书消息不带编号
	ParentRecordID    string                 `json:"parent_record_id,omitempty"` // 父记录的 record_id（多维表格「父记录」自关联字段，空=一级）
	ConversationCount int                    `json:"conversation_count"`         // 关联会话数
	Fields            map[string]interface{} `json:"fields,omitempty"`           // 飞书多维表格原生全部动态字段
	LastSyncedAt      time.Time              `json:"last_synced_at"`             // 最近同步多维表格时间
	CreatedAt         time.Time              `json:"created_at"`                 // 创建时间
	UpdatedAt         time.Time              `json:"updated_at"`                 // 更新时间
}

// Conversation 表示围绕某个开发任务发起的一个飞书群话题/会话
type Conversation struct {
	ID       string `json:"id"`                  // 会话ID (conv_xxxx)
	TaskID   string `json:"task_id,omitempty"`   // 旧：主开发项 ID（只读迁移）
	TaskCode string `json:"task_code,omitempty"` // 旧：主开发项编号（只读迁移）
	// BindingManual 用户在工作台明确选定或清空过绑定。为 true 时，飞书话题同步不再按标题或正文里的开发编号改写 TaskID / TaskCode。
	BindingManual bool `json:"binding_manual,omitempty"`
	// TaskID / TaskCode / TaskIDs / TaskCodes 旧版开发项绑定，只在读取旧数据时由 NormalizeBinding 迁移进 SourceItems 后清空。
	TaskIDs   []string `json:"task_ids,omitempty"`
	TaskCodes []string `json:"task_codes,omitempty"`
	// BindingRev 绑定每改一次加 1（用于判断推送多维表格期间绑定是否又被改过）
	BindingRev int `json:"binding_rev,omitempty"`
	// 多维表格「开发任务」表同步状态：对应行 record_id、上次两边一致时的关联开发项 record_id 快照、工作台侧有未推送修改
	TaskRowID     string   `json:"task_row_id,omitempty"`
	TaskRowLinks  []string `json:"task_row_links,omitempty"`
	TaskRowSynced bool     `json:"task_row_synced,omitempty"` // 快照有效（行已建立且至少一致过一次；快照本身可以为空）
	TaskRowDirty  bool     `json:"task_row_dirty,omitempty"`

	// SourceListID / SourceRecordID 从可配置清单某行发起的会话的来源（只记录，不参与开发项绑定）
	// 旧字段，读取时由 NormalizeSources 迁移进 SourceItems 后清空。
	SourceListID   string `json:"source_list_id,omitempty"`
	SourceRecordID string `json:"source_record_id,omitempty"`
	// SourceItems 关联的清单条目（多对多）：会话绑定的唯一依据，开发清单条目 list_id="dev"。
	SourceItems []SourceItem `json:"source_items,omitempty"`

	Title         string    `json:"title"`                    // 会话主题
	CustomTitle   string    `json:"custom_title,omitempty"`   // 用户自定义标题（只读视图字段，由映射表填充；空=用默认标题）
	RootMessageID string    `json:"root_message_id"`          // 飞书群内该话题帖子根消息ID
	ThreadID      string    `json:"thread_id,omitempty"`      // 飞书群内话题 Thread ID (omt_...)
	ChatID        string    `json:"chat_id"`                  // 飞书群聊 ID
	CreatorID     string    `json:"creator_id,omitempty"`     // 发起人/归属人 Open ID
	CreatorName   string    `json:"creator_name,omitempty"`   // 发起人/归属人 姓名
	CreatorAvatar string    `json:"creator_avatar,omitempty"` // 发起人/归属人 头像 URL
	Status        string    `json:"status"`                   // 会话状态 (active, closed)
	DocToken      string    `json:"doc_token,omitempty"`      // 加密凭据私密云文档 Token
	DocURL        string    `json:"doc_url,omitempty"`        // 私密云文档链接 (仅授权呆呆鸟读取)
	MessageCount  int       `json:"message_count"`            // 累计消息数
	LastMessageAt time.Time `json:"last_message_at"`          // 最后发言时间
	CreatedAt     time.Time `json:"created_at"`               // 发起时间
	UpdatedAt     time.Time `json:"updated_at"`               // 更新时间

	// 低频「有无新消息」检查结果（只取话题最新一条消息的 ID/时间，不拉内容）
	HasNew            bool      `json:"has_new"`                        // 有新消息（会话列表显示红点+「新消息」，打开会话后清除）
	RemoteLatestMsgID string    `json:"remote_latest_msg_id,omitempty"` // 最近一次检查/拉取到的飞书话题最新消息 ID
	RemoteLatestAt    time.Time `json:"remote_latest_at,omitzero"`      // 该消息的创建时间
	HistoryPending    bool      `json:"history_pending,omitempty"`      // 已收到事件，尚待补齐话题历史
	HistoryCursorMS   int64     `json:"history_cursor_ms,omitempty"`    // 最近成功拉到的话题历史时间，事件不会推进此游标

	// Archived / ArchivedAt 只读视图字段：按当前登录人从 ConvArchives 填充，不入库会话本体
	Archived   bool  `json:"archived,omitempty"`
	ArchivedAt int64 `json:"archived_at,omitempty"` // 归档时间（Unix 毫秒）；未归档为 0
}

// Message 表示会话内的一条对话消息
type Message struct {
	SenderID       string    `json:"-"`
	ID             string    `json:"id"`                         // 消息ID
	ConversationID string    `json:"conversation_id"`            // 归属会话ID
	TaskCode       string    `json:"task_code"`                  // 冗余开发编号
	FeishuMsgID    string    `json:"feishu_msg_id,omitempty"`    // 飞书平台 Message ID
	ReplyTo        string    `json:"reply_to,omitempty"`         // 引用回复：被回复消息的飞书 Message ID（话题内 parent_id 且不等于 root_id 时）
	SenderType     string    `json:"sender_type"`                // user (我) | bot (呆呆鸟) | system (系统通知)
	SenderName     string    `json:"sender_name"`                // 发送者显示名称
	SenderAvatar   string    `json:"sender_avatar,omitempty"`    // 头像URL或内嵌标识
	MsgType        string    `json:"msg_type"`                   // text | post | interactive
	Content        string    `json:"content"`                    // 消息文本或 Markdown 渲染内容
	Thinking       string    `json:"thinking,omitempty"`         // 呆呆鸟的思考过程
	IsCard         bool      `json:"is_card,omitempty"`          // 是否为交互卡片
	CardTemplate   string    `json:"card_template,omitempty"`    // 卡片颜色模板
	MentionOpenIDs []string  `json:"mention_open_ids,omitempty"` // 消息 @ 到的用户 open_id（去重；不含 @所有人）
	CreatedAt      time.Time `json:"created_at"`                 // 消息产生时间
}

// DispatchTaskReq 发起开发任务到飞书群话题的请求体
type DispatchTaskReq struct {
	TaskID            string       `json:"task_id"`                    // 任务ID
	ConversationTitle string       `json:"conversation_title"`         // 会话主题
	InitialPrompt     string       `json:"initial_prompt"`             // 对呆呆鸟的首次发言/指令
	AttachDevProfile  bool         `json:"attach_dev_profile"`         // 是否附带个人开发机与Git凭据私密文档（仅本人可见）
	RepoIDs           []string     `json:"repo_ids,omitempty"`         // 本次涉及的仓库（个人配置中的仓库 ID），只在附带私密文档时写入话题
	SourceListID      string       `json:"source_list_id,omitempty"`   // 旧：单个可配置清单来源（兼容，并入 SourceItems）
	SourceRecordID    string       `json:"source_record_id,omitempty"` // 旧：单个可配置清单来源记录
	TaskIDs           []string     `json:"task_ids,omitempty"`         // 多个开发清单条目（与 TaskID 合并去重，第一个为主开发项）
	SourceItems       []SourceItem `json:"source_items,omitempty"`     // 多个可配置清单条目
	SkillIDs          []string     `json:"skill_ids,omitempty"`
	// AuthorizedTask is set only by the authenticated server after Feishu ACL validation.
	AuthorizedTask      *Task          `json:"-"` // 服务端鉴权后的主条目摘要
	AuthorizedSnapshots []SnapshotItem `json:"-"` // 服务端鉴权后的全部关联条目快照（只含本人可见字段）
}

// DevListID 开发清单的固定清单 ID
const DevListID = "dev"

// SourceItem 会话关联的一个可配置清单条目
type SourceItem struct {
	ListID   string `json:"list_id"`
	RecordID string `json:"record_id"`
	Title    string `json:"title,omitempty"` // 发起时的标题快照（清单被删后仍可显示）
}

// NormalizeSources 旧的单来源字段迁移进 SourceItems，去空去重（原地修改）
func (c *Conversation) NormalizeSources() {
	if c == nil {
		return
	}
	items := c.SourceItems
	if l, r := strings.TrimSpace(c.SourceListID), strings.TrimSpace(c.SourceRecordID); l != "" && r != "" {
		items = append([]SourceItem{{ListID: l, RecordID: r}}, items...)
	}
	c.SourceListID, c.SourceRecordID = "", ""
	c.SourceItems = NormalizeSourceItems(items)
}

// NormalizeSourceItems 去掉空项与重复项（按 清单ID+record_id），保留先后顺序；重复项保留首个非空标题
func NormalizeSourceItems(items []SourceItem) []SourceItem {
	var out []SourceItem
	idx := map[string]int{}
	for _, it := range items {
		it.ListID, it.RecordID, it.Title = strings.TrimSpace(it.ListID), strings.TrimSpace(it.RecordID), strings.TrimSpace(it.Title)
		if it.ListID == "" || it.RecordID == "" {
			continue
		}
		k := it.ListID + "\x00" + it.RecordID
		if i, ok := idx[k]; ok {
			if out[i].Title == "" {
				out[i].Title = it.Title
			}
			continue
		}
		idx[k] = len(out)
		out = append(out, it)
	}
	return out
}

// HasSource 会话是否关联了该可配置清单条目
func (c *Conversation) HasSource(listID, recordID string) bool {
	if c == nil {
		return false
	}
	for _, it := range c.SourceItems {
		if it.ListID == listID && it.RecordID == recordID {
			return true
		}
	}
	return c.SourceListID == listID && c.SourceRecordID == recordID && listID != ""
}

// SendMessageReq 在指定会话中发送消息的请求体
type SendMessageReq struct {
	Content string `json:"content"` // 发送内容
}

// DevDocRecord 已创建的个人开发机/Git 凭据私密云文档（仅开发者本人可见），凭据未变化时复用同一份文档
type DevDocRecord struct {
	Token        string    `json:"token"`                   // 云文档 Token
	URL          string    `json:"url"`                     // 云文档链接
	Hash         string    `json:"hash"`                    // 生成文档时开发者凭据内容摘要（feishu.DevProfileHash），变化才新建
	OwnerOpenID  string    `json:"owner_open_id,omitempty"` // 创建时的授权用户 Open ID，换人授权后不复用
	Mock         bool      `json:"mock,omitempty"`          // 是否为离线/mock 模式生成的模拟文档（与真实模式互不复用）
	UserSelected bool      `json:"user_selected,omitempty"` // 用户选定的文档不得被自动替换或删除
	CreatedAt    time.Time `json:"created_at"`              // 创建时间
}

// UpdateTaskStatusReq 修改开发任务状态请求体
type UpdateTaskStatusReq struct {
	Status        TaskStatus `json:"status"`          // 目标状态
	SyncToBitable bool       `json:"sync_to_bitable"` // 是否同步回写多维表格
}

// FeishuUserAuth 飞书个人身份授权凭据与用户画像
type FeishuUserAuth struct {
	AccessToken     string    `json:"access_token"`                // 用户访问凭证 (user_access_token)
	TokenType       string    `json:"token_type"`                  // Bearer
	ExpiresIn       int       `json:"expires_in"`                  // 有效期秒数
	ExpiresAt       time.Time `json:"expires_at"`                  // 过期绝对时间
	RefreshToken    string    `json:"refresh_token,omitempty"`     // 刷新凭据
	RefreshExpireAt time.Time `json:"refresh_expire_at,omitempty"` // 刷新凭据过期时间
	OpenID          string    `json:"open_id"`                     // 飞书用户 Open ID
	UnionID         string    `json:"union_id,omitempty"`          // 飞书用户 Union ID
	Name            string    `json:"name"`                        // 用户姓名 (如 李涛涛)
	EnName          string    `json:"en_name,omitempty"`           // 英文名
	AvatarURL       string    `json:"avatar_url,omitempty"`        // 用户头像 URL
	Email           string    `json:"email,omitempty"`             // 邮箱
	Mobile          string    `json:"mobile,omitempty"`            // 手机号
	AuthType        string    `json:"auth_type"`                   // oauth (网页授权) | manual (手动粘贴)
	AuthorizedAt    time.Time `json:"authorized_at"`               // 授权绑定时间
}

// FeishuAuthStatusResp 授权状态响应
type FeishuAuthStatusResp struct {
	IsAuthorized bool            `json:"is_authorized"`
	UserAuth     *FeishuUserAuth `json:"user_auth,omitempty"`
	AppID        string          `json:"app_id"`
}

// ManualTokenReq 手动绑定 User Access Token 请求体
type ManualTokenReq struct {
	AccessToken string `json:"access_token"`
}

// BitableTableInfo 多维表格数据表基本信息
type BitableTableInfo struct {
	TableID  string `json:"table_id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision,omitempty"`
}

// NormalizeBinding 把旧版开发项绑定（TaskID/TaskCode/TaskIDs/TaskCodes）迁移进 SourceItems（list_id="dev"），
// 然后清空旧字段（原地修改，幂等）。record_id = 旧开发项 ID 去掉 "task_bt_" 前缀；无前缀（如模拟数据 task_001）原样使用。
// 只有编号、没有开发项 ID 的旧绑定无法对应到条目，直接丢弃。
func (c *Conversation) NormalizeBinding() {
	if c == nil {
		return
	}
	src, srcCodes := c.TaskIDs, c.TaskCodes
	if len(src) == 0 && strings.TrimSpace(c.TaskID) != "" {
		src, srcCodes = []string{c.TaskID}, []string{c.TaskCode}
	}
	if len(src) > 0 {
		titles := map[string]string{}
		var dev, others []SourceItem
		for _, it := range c.SourceItems {
			if it.ListID == DevListID {
				dev = append(dev, it)
				if it.Title != "" {
					titles[it.RecordID] = it.Title
				}
				continue
			}
			others = append(others, it)
		}
		var migrated []SourceItem
		for i, id := range src {
			rid := DevRecordID(id)
			if rid == "" {
				continue
			}
			title := titles[rid]
			if title == "" && i < len(srcCodes) {
				title = strings.TrimSpace(srcCodes[i])
			}
			migrated = append(migrated, SourceItem{ListID: DevListID, RecordID: rid, Title: title})
		}
		c.SourceItems = append(append(migrated, dev...), others...)
	}
	c.TaskIDs, c.TaskCodes, c.TaskID, c.TaskCode = nil, nil, "", ""
	c.SourceItems = NormalizeSourceItems(c.SourceItems)
	if len(c.SourceItems) == 0 {
		c.SourceItems = nil
	}
}

// DevTaskIDPrefix 旧版开发项 ID 前缀（task_bt_<record_id>），仅用于迁移旧数据
const DevTaskIDPrefix = "task_bt_"

// DevRecordID 旧版开发项 ID → 开发清单条目 record_id；general/none/空 返回空
func DevRecordID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || isNoTask(id) {
		return ""
	}
	if rid, ok := strings.CutPrefix(id, DevTaskIDPrefix); ok {
		return strings.TrimSpace(rid)
	}
	return id
}

// DevRecordIDs 会话绑定的开发清单条目 record_id（按绑定顺序）
func (c *Conversation) DevRecordIDs() []string {
	var out []string
	for _, it := range c.SourceItems {
		if it.ListID == DevListID {
			out = append(out, it.RecordID)
		}
	}
	return out
}

func isNoTask(id string) bool {
	id = strings.TrimSpace(id)
	return strings.EqualFold(id, "general") || strings.EqualFold(id, "none")
}

// HasBinding 是否关联了任何清单条目
func (c *Conversation) HasBinding() bool {
	return c != nil && len(c.SourceItems) > 0
}

// SetDevBinding 用一组开发清单条目替换会话的开发清单绑定（其他清单条目保留）。返回绑定集合是否有变化。
func (c *Conversation) SetDevBinding(items []SourceItem) bool {
	before := c.DevRecordIDs()
	var others []SourceItem
	for _, it := range c.SourceItems {
		if it.ListID != DevListID {
			others = append(others, it)
		}
	}
	var dev []SourceItem
	for _, it := range items {
		it.ListID = DevListID
		dev = append(dev, it)
	}
	c.SourceItems = NormalizeSourceItems(append(dev, others...))
	if len(c.SourceItems) == 0 {
		c.SourceItems = nil
	}
	return !slices.Equal(before, c.DevRecordIDs())
}

// Clone 深拷贝会话（切片字段独立）
func (c *Conversation) Clone() *Conversation {
	if c == nil {
		return nil
	}
	cp := *c
	cp.TaskIDs = slices.Clone(c.TaskIDs)
	cp.TaskCodes = slices.Clone(c.TaskCodes)
	cp.TaskRowLinks = slices.Clone(c.TaskRowLinks)
	cp.SourceItems = slices.Clone(c.SourceItems)
	return &cp
}

// WorkspaceLink 某人在某个会话/开发项下关联的一个飞书文件夹/文件/知识库节点（每人独立）
type WorkspaceLink struct {
	ID       string    `json:"id"`
	Source   string    `json:"source"`             // drive | wiki
	Kind     string    `json:"kind"`               // folder | file | space | node
	Token    string    `json:"token"`              // 云盘 token；知识库为 node_token（space 时为空）
	SpaceID  string    `json:"space_id,omitempty"` // 知识库空间 ID
	ObjType  string    `json:"obj_type,omitempty"` // 知识库节点对应的文档类型
	Name     string    `json:"name"`
	URL      string    `json:"url,omitempty"`
	IsGlobal bool      `json:"is_global,omitempty"`
	AddedAt  time.Time `json:"added_at"`
}

// CommChat 是项目关联的飞书沟通群。
type CommChat struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name,omitempty"`
}

// Project 项目（类租户架构）：支持多项目隔离，每个项目独立配置飞书群、多维表格与工作区默认文件
type Project struct {
	ID                    string                  `json:"id"`
	Name                  string                  `json:"name"`
	Description           string                  `json:"description,omitempty"`
	Icon                  string                  `json:"icon,omitempty"`
	GroupChatID           string                  `json:"group_chat_id,omitempty"`
	GroupName             string                  `json:"group_name,omitempty"`
	CommChats             []CommChat              `json:"comm_chats,omitempty"`
	AppToken              string                  `json:"app_token,omitempty"`
	TableID               string                  `json:"table_id,omitempty"`
	BackgroundFiles       []ProjectBackground     `json:"background_files,omitempty"`
	GlobalLinks           []WorkspaceLink         `json:"global_links,omitempty"`
	MemberIDs             []string                `json:"member_ids,omitempty"`
	MemberRoles           map[string]string       `json:"member_roles,omitempty"`
	InsightMemberIDs      []string                `json:"insight_member_ids,omitempty"`
	AdminIDs              []string                `json:"admin_ids,omitempty"`
	MembersManaged        bool                    `json:"members_managed,omitempty"`
	RepoURL               string                  `json:"repo_url,omitempty"`
	ServerHost            string                  `json:"server_host,omitempty"`
	DriveCacheProjectID   string                  `json:"drive_cache_project_id,omitempty"`
	DriveCacheFolderToken string                  `json:"drive_cache_folder_token,omitempty"`
	DriveCacheFolderURL   string                  `json:"drive_cache_folder_url,omitempty"`
	BitableSettings       *ProjectBitableSettings `json:"bitable_settings,omitempty"`
	CreatedAt             time.Time               `json:"created_at"`
	UpdatedAt             time.Time               `json:"updated_at"`
}

type ProjectBackground struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type ProjectBitableSettings struct {
	Enabled bool              `json:"enabled"`
	ViewID  string            `json:"view_id,omitempty"`
	Fields  map[string]string `json:"field_mapping,omitempty"`
}
