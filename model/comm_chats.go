package model

import "time"

type CommChatFile struct {
	Kind string `json:"kind"`
	Type string `json:"type"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// UserCommPin 是某个人在某个项目里选择显示的沟通群，含已读位置。不进入项目公共配置。
type UserCommPin struct {
	ChatID      string    `json:"chat_id"`
	Name        string    `json:"name"`
	ReadThrough time.Time `json:"read_through"`
	Unread      int       `json:"unread"`
}

// CommChatView 是沟通群页签看到的一条：顺序与本人保存的一致，未读只对仍在群里的人生效。
type CommChatView struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
	InChat bool   `json:"in_chat"`
	Unread int    `json:"unread"`
}

type CommChatMessage struct {
	Deleted      bool           `json:"-"`
	MessageID    string         `json:"message_id"`
	ChatID       string         `json:"chat_id"`
	SenderID     string         `json:"sender_id"`
	SenderName   string         `json:"sender_name"`
	SenderAvatar string         `json:"sender_avatar"`
	SenderType   string         `json:"sender_type"`
	MsgType      string         `json:"msg_type"`
	ReplyTo      string         `json:"reply_to,omitempty"`
	Content      string         `json:"content"`
	Files        []CommChatFile `json:"files"`
	CreatedAt    time.Time      `json:"created_at"`
}
