package model

import "time"

type CommChatFile struct {
	Kind string `json:"kind"`
	Type string `json:"type"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type CommChatMessage struct {
	MessageID    string         `json:"message_id"`
	ChatID       string         `json:"chat_id"`
	SenderID     string         `json:"sender_id"`
	SenderName   string         `json:"sender_name"`
	SenderAvatar string         `json:"sender_avatar"`
	SenderType   string         `json:"sender_type"`
	MsgType      string         `json:"msg_type"`
	Content      string         `json:"content"`
	Files        []CommChatFile `json:"files"`
	CreatedAt    time.Time      `json:"created_at"`
}
