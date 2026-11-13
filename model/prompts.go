package model

import "time"

// GeneralPromptMenuID 「通用协同」（发起会话时未选条目）在个人提示词里的菜单 ID
const GeneralPromptMenuID = "_general"

// PersonalPrompt 某人在某个项目、某个发起位置（菜单）上的个人提示词与默认 Skill。
// Template 为空表示沿用管理员模板（或系统默认）。
type PersonalPrompt struct {
	MenuID    string    `json:"menu_id"`
	Template  string    `json:"template,omitempty"`
	SkillIDs  []string  `json:"skill_ids,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PersonalSkill 某人在某个项目上传的 Skill 附件（文件存在本人飞书云盘，这里只记链接）
type PersonalSkill struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	FileName   string    `json:"file_name"`
	Size       int       `json:"size"`
	URL        string    `json:"url,omitempty"`
	Mock       bool      `json:"mock,omitempty"` // 离线模式：没有真正上传
	UploadedAt time.Time `json:"uploaded_at"`
}
