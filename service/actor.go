package service

import (
	"errors"
	"fmt"
	"strings"

	"ibpc-workbench/model"
)

var (
	// ErrNoActor 写操作缺少当前登录用户
	ErrNoActor = errors.New("缺少当前登录用户")
	// ErrDevProfileEmpty 附带开发环境，但本人还没有保存开发机与 Git 信息
	// ErrCrossListItems 新建会话选的条目来自多个清单（一个会话只能关联同一清单的条目）
	ErrCrossListItems  = errors.New("不能跨清单发起会话：所选条目须来自同一个清单")
	ErrDevProfileEmpty = errors.New("还没有保存个人开发机与 Git 信息，请先到「个人配置」填写并保存")
	// ErrRemoteMessageNotFound 飞书里话题的根消息已不存在（被删除或失效），无法再往这个话题发消息
	ErrRemoteMessageNotFound = errors.New("该话题的根消息已在飞书群中被删除或失效，无法继续发送，请新建会话")
	// ErrAuthMismatch 客户端上装载的个人令牌不属于当前登录用户（不应发生；发生时宁可失败也不能冒用他人身份）
	ErrAuthMismatch = errors.New("飞书个人授权与当前登录用户不一致，请重新完成个人授权")
)

// Actor 发起操作的登录用户。HTTP 层从会话里取出后显式传给 service，
// 发送人、发起人、个人画像、私密文档都按它区分，不再取全局配置里的某个人。
type Actor struct {
	OpenID    string
	Name      string
	AvatarURL string
}

// ActorFromUser 由登录用户构造 Actor（nil 安全，返回零值）
func ActorFromUser(u *model.WorkbenchUser) Actor {
	if u == nil {
		return Actor{}
	}
	return Actor{
		OpenID:    strings.TrimSpace(u.OpenID),
		Name:      strings.TrimSpace(u.Name),
		AvatarURL: strings.TrimSpace(u.AvatarURL),
	}
}

// displayName 展示用姓名，没有姓名时退回 open_id
func (a Actor) displayName() string {
	if a.Name != "" {
		return a.Name
	}
	return a.OpenID
}

// actorAvatar 头像：优先登录信息里的，其次按姓名查通讯录缓存；查不到返回空（前端显示首字占位）
func (s *WorkbenchService) actorAvatar(a Actor) string {
	if a.AvatarURL != "" {
		return a.AvatarURL
	}
	if a.Name != "" {
		return s.store.GetUserAvatar(a.Name)
	}
	return ""
}

// requireActor 校验写操作有登录用户，并确认客户端上装载的个人令牌（若有）确实属于该用户。
// 令牌是用来「以本人身份」发消息、建文档的，装错了就是冒用别人，所以宁可失败。
func (s *WorkbenchService) requireActor(a Actor) error {
	if a.OpenID == "" {
		return ErrNoActor
	}
	if cur := s.client.GetUserAuth(); cur != nil && cur.OpenID != "" && cur.OpenID != a.OpenID {
		return fmt.Errorf("%w（当前装载的是 %s，登录用户是 %s）", ErrAuthMismatch, cur.OpenID, a.OpenID)
	}
	return nil
}
