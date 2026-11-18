package model

import (
	"maps"
	"slices"
	"time"
)

// ListDef 可配置清单定义：左侧菜单中「开发清单」下方的一项，对应一张飞书多维表格。
type ListDef struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Icon           string    `json:"icon,omitempty"`
	Order          int       `json:"order"`
	AppToken       string    `json:"app_token"`
	TableID        string    `json:"table_id"`
	ViewID         string    `json:"view_id,omitempty"`
	SummaryField   string    `json:"summary_field,omitempty"`   // 留空时追加到说明类文本字段
	TitleField     string    `json:"title_field,omitempty"`     // 发起会话时作为标题的字段；空=第一个文本字段
	AssigneeField  string    `json:"assignee_field,omitempty"`  // 负责人字段：「和我相关」按它判断；空=不提供该筛选
	ParentField    string    `json:"parent_field,omitempty"`    // 父子关联字段（单向/双向关联本表）：设置后清单按树形显示；空=平铺
	PromptTemplate string    `json:"prompt_template,omitempty"` // 首次发起会话指令模板，支持 {字段名} 变量
	Editable       bool      `json:"editable"`                  // 允许创建和编辑记录
	Kind           string    `json:"kind,omitempty"`            // development uses the task-oriented view
	AllowDispatch  bool      `json:"allow_dispatch"`            // 行上显示「发起会话」
	SourceURL      string    `json:"source_url,omitempty"`      // 管理员粘贴的原始链接
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

const ListKindDevelopment = "development"

// ListField 清单字段定义（同步时写入）
type ListField struct {
	Name     string   `json:"name"`
	Type     int      `json:"type"`
	UIType   string   `json:"ui_type,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"`
	Primary  bool     `json:"primary,omitempty"`
	Multiple *bool    `json:"multiple,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// PersonOption 人员搜索候选人（编辑人员字段时返回给前端选择）
type PersonOption struct {
	OpenID    string `json:"open_id"`
	Name      string `json:"name"`
	EnName    string `json:"en_name,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Role      string `json:"role,omitempty"`
	Email     string `json:"email,omitempty"`
}

// ListImage 附件字段里的一个文件（页面按扩展名决定是否显示为图片缩略图）
type ListImage struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ListRecord 清单记录：字段值已格式化为展示文本；超链接 / 附件字段另存原始地址，
// 供页面把超链接渲染成可点击链接、把图片渲染成缩略图。
type ListRecord struct {
	RecordID         string                 `json:"record_id"`
	LastModifiedTime int64                  `json:"last_modified_time,omitempty"`
	Fields           map[string]string      `json:"fields"`
	Links            map[string]string      `json:"links,omitempty"`
	Images           map[string][]ListImage `json:"images,omitempty"`
	LinkIDs          map[string][]string    `json:"link_ids,omitempty"` // 关联字段的被关联 record_id（父子关联字段树形显示用）
	UserIDs          map[string][]string    `json:"user_ids,omitempty"` // 人员字段的 open_id 列表（编辑人员字段回写用）
}

// ListCache 清单本地缓存
type ListCache struct {
	Revision     int64        `json:"revision,omitempty"`
	Fields       []ListField  `json:"fields"`
	Records      []ListRecord `json:"records"`
	Partial      bool         `json:"partial,omitempty"`
	LastSyncedAt time.Time    `json:"last_synced_at,omitempty"`
	LastError    string       `json:"last_error,omitempty"`
	LastErrorAt  time.Time    `json:"last_error_at,omitempty"`
}

// SnapshotItem 发起会话时捕获的单条多维表格记录快照（仅包含发起人本人有权查看的字段）
type SnapshotItem struct {
	ListID           string                 `json:"list_id"`
	ListName         string                 `json:"list_name,omitempty"`
	AppToken         string                 `json:"app_token,omitempty"`
	TableID          string                 `json:"table_id,omitempty"`
	RecordID         string                 `json:"record_id"`
	Seq              int                    `json:"seq,omitempty"`
	Code             string                 `json:"code,omitempty"`
	Title            string                 `json:"title,omitempty"`
	Fields           map[string]string      `json:"fields,omitempty"`
	Links            map[string]string      `json:"links,omitempty"`
	Images           map[string][]ListImage `json:"images,omitempty"`
	LastModifiedTime int64                  `json:"last_modified_time,omitempty"`
}

// Clone 返回 SnapshotItem 的深拷贝
func (it SnapshotItem) Clone() SnapshotItem {
	cp := it
	cp.Fields = maps.Clone(it.Fields)
	cp.Links = maps.Clone(it.Links)
	if it.Images != nil {
		cp.Images = make(map[string][]ListImage, len(it.Images))
		for k, v := range it.Images {
			cp.Images[k] = slices.Clone(v)
		}
	}
	return cp
}

// ConversationSnapshot 发起会话瞬间落库的 JSON 证据快照（不在群聊正文展示）
type ConversationSnapshot struct {
	ConversationID string         `json:"conversation_id"`
	CreatedAt      time.Time      `json:"created_at"`
	CreatedBy      string         `json:"created_by,omitempty"`
	CreatedByName  string         `json:"created_by_name,omitempty"`
	ListID         string         `json:"list_id,omitempty"`
	ListName       string         `json:"list_name,omitempty"`
	AppToken       string         `json:"app_token,omitempty"`
	TableID        string         `json:"table_id,omitempty"`
	Items          []SnapshotItem `json:"items"`
}

// Clone 返回 ConversationSnapshot 的深拷贝
func (s *ConversationSnapshot) Clone() *ConversationSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Items != nil {
		cp.Items = make([]SnapshotItem, len(s.Items))
		for i, it := range s.Items {
			cp.Items[i] = it.Clone()
		}
	}
	return &cp
}
