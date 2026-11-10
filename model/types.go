package model

import (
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
	FieldID   string   `json:"field_id"`
	FieldName string   `json:"field_name"`
	Type      int      `json:"type"`
	UIType    string   `json:"ui_type,omitempty"`
	IsPrimary bool     `json:"is_primary"`
	Options   []string `json:"options,omitempty"` // 单选/多选的选项名（同步时写入，页面读取不再打飞书）
}

// ServerProfile 个人专属开发机配置
type ServerProfile struct {
	Host     string `yaml:"host" json:"host"`         // 主机IP或内网域名
	Port     int    `yaml:"port" json:"port"`         // SSH端口 (默认 22)
	Username string `yaml:"username" json:"username"` // SSH 登录用户名
	Password string `yaml:"password" json:"password"` // 登录密码 (仅通过私密云文档授权呆呆鸟)
	SSHKey   string `yaml:"ssh_key" json:"ssh_key"`   // 私钥路径或内容
	WorkDir  string `yaml:"work_dir" json:"work_dir"` // 远程工作根目录
}

// GitProfile 个人代码仓账号与鉴权配置
type GitProfile struct {
	RepoURL  string `yaml:"repo_url" json:"repo_url"` // Git 仓库地址
	Username string `yaml:"username" json:"username"` // Git 账号
	Token    string `yaml:"token" json:"token"`       // Git 访问凭据 (Token/密码)
	Branch   string `yaml:"branch" json:"branch"`     // 目标开发分支
}

// DeveloperProfile 个人开发全局环境画像
type DeveloperProfile struct {
	DeveloperName string            `yaml:"developer_name" json:"developer_name"` // 开发者姓名 (如 李涛涛)
	EmployeeID    string            `yaml:"employee_id" json:"employee_id"`       // 员工工号/邮箱
	FeishuOpenID  string            `yaml:"feishu_open_id" json:"feishu_open_id"` // 飞书 OpenID
	Server        ServerProfile     `yaml:"server" json:"server"`                 // 专属开发机
	Git           GitProfile        `yaml:"git" json:"git"`                       // Git 账号与仓库
	CustomEnv     map[string]string `yaml:"custom_env" json:"custom_env"`         // 扩展环境变量
}

// IsEmpty 开发机与 Git 都还没填写（用来拦住「附带开发环境」生成一份空文档）
func (p DeveloperProfile) IsEmpty() bool {
	return strings.TrimSpace(p.Server.Host) == "" && strings.TrimSpace(p.Git.RepoURL) == ""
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
	ParentRecordID    string                 `json:"parent_record_id,omitempty"` // 父记录的 record_id（多维表格「父记录」自关联字段，空=一级）
	ConversationCount int                    `json:"conversation_count"`         // 关联会话数
	Fields            map[string]interface{} `json:"fields,omitempty"`           // 飞书多维表格原生全部动态字段
	LastSyncedAt      time.Time              `json:"last_synced_at"`             // 最近同步多维表格时间
	CreatedAt         time.Time              `json:"created_at"`                 // 创建时间
	UpdatedAt         time.Time              `json:"updated_at"`                 // 更新时间
}

// Conversation 表示围绕某个开发任务发起的一个飞书群话题/会话
type Conversation struct {
	ID       string `json:"id"`        // 会话ID (conv_xxxx)
	TaskID   string `json:"task_id"`   // 归属开发任务ID
	TaskCode string `json:"task_code"` // 开发编号
	// BindingManual 用户在工作台明确选定或清空过绑定。为 true 时，飞书话题同步不再按标题或正文里的开发编号改写 TaskID / TaskCode。
	BindingManual bool      `json:"binding_manual,omitempty"`
	Title         string    `json:"title"`                    // 会话主题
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
}

// Message 表示会话内的一条对话消息
type Message struct {
	ID             string    `json:"id"`                      // 消息ID
	ConversationID string    `json:"conversation_id"`         // 归属会话ID
	TaskCode       string    `json:"task_code"`               // 冗余开发编号
	FeishuMsgID    string    `json:"feishu_msg_id,omitempty"` // 飞书平台 Message ID
	ReplyTo        string    `json:"reply_to,omitempty"`      // 引用回复：被回复消息的飞书 Message ID（话题内 parent_id 且不等于 root_id 时）
	SenderType     string    `json:"sender_type"`             // user (我) | bot (呆呆鸟) | system (系统通知)
	SenderName     string    `json:"sender_name"`             // 发送者显示名称
	SenderAvatar   string    `json:"sender_avatar,omitempty"` // 头像URL或内嵌标识
	MsgType        string    `json:"msg_type"`                // text | post | interactive
	Content        string    `json:"content"`                 // 消息文本或 Markdown 渲染内容
	Thinking       string    `json:"thinking,omitempty"`      // 呆呆鸟的思考过程
	IsCard         bool      `json:"is_card,omitempty"`       // 是否为交互卡片
	CardTemplate   string    `json:"card_template,omitempty"` // 卡片颜色模板
	CreatedAt      time.Time `json:"created_at"`              // 消息产生时间
}

// DispatchTaskReq 发起开发任务到飞书群话题的请求体
type DispatchTaskReq struct {
	TaskID            string `json:"task_id"`            // 任务ID
	ConversationTitle string `json:"conversation_title"` // 会话主题
	InitialPrompt     string `json:"initial_prompt"`     // 对呆呆鸟的首次发言/指令
	AttachDevProfile  bool   `json:"attach_dev_profile"` // 是否附带个人开发机与Git凭据私密文档（仅本人可见）
}

// SendMessageReq 在指定会话中发送消息的请求体
type SendMessageReq struct {
	Content string `json:"content"` // 发送内容
}

// DevDocRecord 已创建的个人开发机/Git 凭据私密云文档（仅开发者本人可见），凭据未变化时复用同一份文档
type DevDocRecord struct {
	Token       string    `json:"token"`                   // 云文档 Token
	URL         string    `json:"url"`                     // 云文档链接
	Hash        string    `json:"hash"`                    // 生成文档时开发者凭据内容摘要（feishu.DevProfileHash），变化才新建
	OwnerOpenID string    `json:"owner_open_id,omitempty"` // 创建时的授权用户 Open ID，换人授权后不复用
	Mock        bool      `json:"mock,omitempty"`          // 是否为离线/mock 模式生成的模拟文档（与真实模式互不复用）
	CreatedAt   time.Time `json:"created_at"`              // 创建时间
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
	TableID string `json:"table_id"`
	Name    string `json:"name"`
}
