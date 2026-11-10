package feishu

import "testing"

func textMsgFrom(senderID string) rawFeishuMessage {
	var raw rawFeishuMessage
	raw.MessageID = "om_1"
	raw.MsgType = "text"
	raw.CreateTime = "1700000000123"
	raw.Body.Content = `{"text":"hi"}`
	raw.Sender.ID = senderID
	return raw
}

// 发送人的名字与头像按 Open ID 反查（工作台成员、通讯录），不再把某个写死的 Open ID 当成固定的人
func TestParseFeishuMessage_SenderResolvedByLookupNotHardcoded(t *testing.T) {
	cfg := newTestConfig("http://x")
	cfg.Feishu.MyUserID = "ou_me"
	cfg.Feishu.MyUserName = "配置里的名字"
	im := NewIMService(NewClient(cfg), cfg)
	im.SetUserLookup(func(id string) (string, string) {
		switch id {
		case "ou_taoyu":
			return "陶雨", "https://a.example/taoyu.png"
		case "ou_me_with_profile":
			return "", ""
		}
		return "", ""
	})

	// 1) 普通成员：用反查到的名字和头像
	m := im.parseFeishuMessage(textMsgFrom("ou_taoyu"))
	if m.SenderType != "user" || m.SenderName != "陶雨" || m.SenderAvatar != "https://a.example/taoyu.png" {
		t.Errorf("应按 Open ID 反查名字与头像: %+v", m)
	}

	// 2) 旧代码里写死过的那个 Open ID：不再有特殊待遇，反查不到就是「项目协作者」，不会凭空变成某个人
	m = im.parseFeishuMessage(textMsgFrom("ou_addef40d53fdd4b54cd6011bbe9cc01c"))
	if m.SenderName != "项目协作者" || m.SenderAvatar != "" {
		t.Errorf("不应再写死某个 Open ID 的姓名 / 头像: %+v", m)
	}

	// 3) 配置里的「当前开发者」：反查不到时才用配置的名字兜底
	m = im.parseFeishuMessage(textMsgFrom("ou_me"))
	if m.SenderName != "配置里的名字" {
		t.Errorf("反查不到时应使用配置里的名字兜底: %+v", m)
	}

	// 4) 反查到了就以反查为准
	im.SetUserLookup(func(id string) (string, string) {
		if id == "ou_me" {
			return "真实姓名", "https://a.example/me.png"
		}
		return "", ""
	})
	m = im.parseFeishuMessage(textMsgFrom("ou_me"))
	if m.SenderName != "真实姓名" || m.SenderAvatar != "https://a.example/me.png" {
		t.Errorf("反查结果应优先于配置: %+v", m)
	}
}
