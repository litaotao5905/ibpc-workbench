package model

import (
	"errors"
	"time"
)

const (
	// RoleAdmin 可管理成员，并可修改租户级飞书 / 多维表格配置。
	RoleAdmin = "admin"
	// RoleMember 可使用工作台与本人的飞书个人身份，不能管理成员或租户配置。
	RoleMember = "member"

	// SeedAdminOpenID 种子管理员（李涛涛）。首次启动写入成员表，角色固定为 admin。
	SeedAdminOpenID = "ou_addef40d53fdd4b54cd6011bbe9cc01c"
	// SeedAdminName 种子管理员显示名（飞书登录成功后会用飞书姓名覆盖）。
	SeedAdminName = "李涛涛"
	// ObsoleteAdminOpenID 已停用的旧 Open ID。不得再当作管理员，也不会自动开通。
	ObsoleteAdminOpenID = "ou_c43348da78d122f43dc21302b938e30f"
)

var (
	// ErrNotMember 飞书身份通过，但已被管理员移除或停用。
	ErrNotMember = errors.New("该飞书账号未开通或已被管理员移除，请联系管理员")
	// ErrLastAdmin 操作会让管理员数量变为 0。
	ErrLastAdmin = errors.New("至少需要保留一名管理员")
	// ErrSeedProtected 种子管理员不可移除、不可降级。
	ErrSeedProtected = errors.New("不能移除或降级种子管理员")
	// ErrObsoleteAdmin 旧 Open ID 不能再被设为管理员。
	ErrObsoleteAdmin = errors.New("该 Open ID 已停用，不能设为管理员")
)

// ValidRole 只允许 admin 与 member。
func ValidRole(role string) bool {
	return role == RoleAdmin || role == RoleMember
}

// WorkbenchUser 工作台登录身份（会话绑 open_id；不含 user_access_token）。
type WorkbenchUser struct {
	OpenID      string    `json:"open_id"`
	Name        string    `json:"name"`
	EnName      string    `json:"en_name,omitempty"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	Email       string    `json:"email,omitempty"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	LastLoginAt time.Time `json:"last_login_at,omitempty"`
}

// CurrentAuthScopeVersion is the OAuth scope version required for active sessions.
const CurrentAuthScopeVersion = 1

// Session 登录会话。ID 写入 HttpOnly cookie，服务端按 ID 解析到 open_id。
type Session struct {
	ID           string    `json:"id"`
	OpenID       string    `json:"open_id"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	ScopeVersion int       `json:"scope_version,omitempty"`
}
