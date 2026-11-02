package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ibpc-workbench/config"
)

// loadSampleItem 读取 testdata/msg_*.json（飞书消息接口 items 原始条目，真实群取证样例，不含密钥）
func loadSampleItem(t *testing.T, name string) rawFeishuMessage {
	t.Helper()
	var it rawFeishuMessage
	if err := json.Unmarshal([]byte(readTestdata(t, name)), &it); err != nil {
		t.Fatalf("解析样例 %s 失败: %v", name, err)
	}
	return it
}

func newTestIMService() *IMService {
	cfg := &config.AppConfig{}
	cfg.Feishu.BotName = "呆呆鸟"
	cfg.Feishu.MyUserID = "ou_me"
	cfg.Feishu.MyUserName = "李涛涛"
	return NewIMService(nil, cfg)
}

// 真实样例逐类型解析：图片/文件/文本/富文本（at、链接、图片、代码块）/系统消息/卡片
func TestParseFeishuMessage_RealSamples(t *testing.T) {
	s := newTestIMService()
	cases := []struct {
		file        string
		wantEqual   string
		contains    []string
		notContains []string
		senderType  string
		replyTo     string
	}{
		{
			file:      "msg_image.json",
			wantEqual: "![图片](feishu-res://image/om_x100b616debb830a4cf02bd80f04b11d/img_v3_02170_1ade24dc-0e9b-4da0-861d-69f5c7bdda4g)",
			// parent_id == root_id：话题内普通回复，不是引用回复
			senderType: "bot",
		},
		{
			file:      "msg_file.json",
			wantEqual: "[📎 YumIDP-源码精简版.zip](feishu-res://file/om_x100b62d875cdaca0cef8d6e0d6d56b2/file_v3_0016r_93a8b31c-d66b-45ac-ac0c-cfddfb1a566g?name=YumIDP-%E6%BA%90%E7%A0%81%E7%B2%BE%E7%AE%80%E7%89%88.zip)",
		},
		{
			file:      "msg_text.json",
			wantEqual: "你来看一下项目 RFP，看看移动端要做哪些内容？",
		},
		{
			file: "msg_post.json",
			contains: []string{
				"### 工作台OAuth与UI\n\n**@呆呆鸟**  请处理 iBPC 开发工作台两件事",
				"本地访问 [http://127.0.0.1:8099](http://127.0.0.1:8099)，回调应为 [http://127.0.0.1:8099/api/feishu/oauth/callback](http://127.0.0.1:8099/api/feishu/oauth/callback)。",
				"\n2）按「简洁、美观、精致」重构一版 UI/UE（页面观感与交互）。\n",
				"[文件夹](https://u0vocx8xrmg.feishu.cn/drive/folder/Hfykf0O8sltqyidEn8LcB4KynBh)",
				"[源码包 zip](https://u0vocx8xrmg.feishu.cn/file/BLXqbJwFZoKAD6xvqmAcWMzZnvJ)",
			},
			notContains: []string{"@_user_1", "feishu-res://"},
		},
		{
			file: "msg_feat_post_img.json",
			contains: []string{
				"参见这份妙记[https://yumchina.feishu.cn/minutes/obcnw1615jk3ai7x9jikz7r5](https://yumchina.feishu.cn/minutes/obcnw1615jk3ai7x9jikz7r5)",
				"\n![图片](feishu-res://image/om_",
				"/img_v3_0216v_b31f67c2-645a-45e8-8b1e-710898b558cg)",
			},
			notContains: []string{"[图片]\n", "/_/"},
		},
		{
			file: "msg_feat_post_code_block.json",
			contains: []string{
				"客户提供的零信任（VPN）\n\n```\nhttps://u0vocx8xrmg.feishu.cn/wiki/Epe4w3bQriTOyWk1JKacwqZpnVg?from=from_copylink\n```\n",
				"，在Linux服务器上不支持",
			},
			notContains: []string{"plain_text"},
		},
		{
			file:       "msg_system.json",
			wantEqual:  "刘军 邀请 熊小亮、陶雨、李涛涛、胡建飞、马丽蓉、葛尧 加入了群聊。新成员可查看全部历史消息。",
			senderType: "system",
		},
		{
			file: "msg_interactive.json",
			contains: []string{
				"**✅ Claude Code · 运行结束**",
				"| 任务 | 状态 | 耗时 | 模型 | 费用 | 进展 | 类型 |",
				"本轮已结束，可直接在话题里继续对话",
			},
			notContains: []string{"8561d288-df17-4c96-8aa3-90200d9c6d5c", "🧠 模型"},
			senderType:  "bot",
		},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw := loadSampleItem(t, tc.file)
			msg := s.parseFeishuMessage(raw)
			got := msg.Content
			if tc.wantEqual != "" && got != tc.wantEqual {
				t.Fatalf("got %q\nwant %q", got, tc.wantEqual)
			}
			for _, w := range tc.contains {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in:\n%s", w, got)
				}
			}
			for _, w := range tc.notContains {
				if strings.Contains(got, w) {
					t.Errorf("unexpected %q in:\n%s", w, got)
				}
			}
			if tc.senderType != "" && msg.SenderType != tc.senderType {
				t.Errorf("SenderType = %q, want %q", msg.SenderType, tc.senderType)
			}
			if msg.ReplyTo != tc.replyTo {
				t.Errorf("ReplyTo = %q, want %q", msg.ReplyTo, tc.replyTo)
			}
		})
	}
}

func TestParseMessageBody_Constructed(t *testing.T) {
	post := `{"title":"","content":[
		[{"tag":"text","text":"加粗","style":["bold"]},{"tag":"text","text":" 斜体 ","style":["italic"]},{"tag":"text","text":"删除","style":["lineThrough"]},{"tag":"text","text":"全部","style":["bold","italic","underline"]}],
		[{"tag":"text","text":"- 列表一"}],
		[{"tag":"text","text":"- 列表二"}],
		[{"tag":"at","user_id":"@_user_2"},{"tag":"at","user_id":"@_all"}],
		[{"tag":"a","href":"https://example.com/a b(1)","text":"含[括号]链接","style":["bold"]}],
		[{"tag":"code_block","language":"GO","text":"x := \"` + "```" + `\"\n"}]
	]}`
	mentions := []rawMention{{Key: "@_user_1", Name: "张三"}, {Key: "@_user_2", Name: "李四"}, {Key: "@_user_10", Name: "王十"}}
	cases := []struct {
		name     string
		msgType  string
		raw      string
		want     string
		contains []string
	}{
		{name: "text @ 替换（长 key 优先）", msgType: "text", raw: `{"text":"@_user_1 和 @_user_10 看下，@_all"}`,
			want: "@张三 和 @王十 看下，@所有人"},
		{name: "post 样式/列表/at/链接/代码块", msgType: "post", raw: post, contains: []string{
			"**加粗** *斜体* ~~删除~~***全部***\n- 列表一\n- 列表二\n\n**@李四** **@所有人**\n",
			"**[含\\[括号\\]链接](https://example.com/a%20b%281%29)**",
			"````go\nx := \"```\"\n````",
		}},
		{name: "sticker", msgType: "sticker", raw: `{"file_key":"v3_x"}`, want: "[表情]"},
		{name: "audio", msgType: "audio", raw: `{"file_key":"file_a","duration":3000}`, want: "[语音]"},
		{name: "media 可下载", msgType: "media", raw: `{"file_key":"file_m","image_key":"img_m","file_name":"演示.mp4"}`,
			want: "[视频] [📎 演示.mp4](feishu-res://file/om_self/file_m?name=%E6%BC%94%E7%A4%BA.mp4)"},
		{name: "share_chat", msgType: "share_chat", raw: `{"chat_id":"oc_1"}`, want: "[群名片]"},
		{name: "share_user", msgType: "share_user", raw: `{"user_id":"ou_1"}`, want: "[个人名片]"},
		{name: "location", msgType: "location", raw: `{"name":"上海","longitude":"1","latitude":"2"}`, want: "[位置] 上海"},
		{name: "未知类型", msgType: "brand_new", raw: `{"x":1}`, want: "[不支持的消息类型: brand_new]"},
		{name: "非法 key 不生成引用", msgType: "image", raw: `{"image_key":"../etc/passwd"}`, want: "[图片]"},
		{name: "卡片图片", msgType: "interactive", raw: `{"elements":[{"tag":"img","img_key":"img_card_1"},{"tag":"markdown","content":"见图 ![示意](img_card_2)"}]}`,
			contains: []string{"![图片](feishu-res://image/om_self/img_card_1)", "![示意](feishu-res://image/om_self/img_card_2)"}},
		{name: "系统消息未知模板只替换变量", msgType: "system", raw: `{"template":"{from_user} did something to {to_chatters}","from_user":["甲"],"to_chatters":["乙","丙"]}`,
			want: "甲 did something to 乙、丙"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseMessageBody(tc.msgType, tc.raw, "om_self", mentions)
			if tc.want != "" && got != tc.want {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
			for _, w := range tc.contains {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in:\n%s", w, got)
				}
			}
		})
	}
}

// 引用回复：parent_id 存在且不等于 root_id
func TestParseFeishuMessage_ReplyTo(t *testing.T) {
	s := newTestIMService()
	raw := rawFeishuMessage{MessageID: "om_3", RootID: "om_1", ParentID: "om_2", MsgType: "text"}
	raw.Body.Content = `{"text":"好的"}`
	if got := s.parseFeishuMessage(raw).ReplyTo; got != "om_2" {
		t.Fatalf("ReplyTo = %q, want om_2", got)
	}
	raw.ParentID = "om_1"
	if got := s.parseFeishuMessage(raw).ReplyTo; got != "" {
		t.Fatalf("直接回复根消息不应视为引用回复，ReplyTo = %q", got)
	}
}

// 合并转发：按 upper_message_id 渲染为引用块，子消息资源绑定到顶层容器 ID，支持嵌套
func TestRenderMergeForwardItems(t *testing.T) {
	s := newTestIMService()
	mk := func(id, upper, typ, sender, senderType, content string) rawFeishuMessage {
		var it rawFeishuMessage
		it.MessageID, it.UpperMessageID, it.MsgType = id, upper, typ
		it.Sender.ID, it.Sender.SenderType = sender, senderType
		it.Body.Content = content
		return it
	}
	items := []rawFeishuMessage{
		mk("om_top", "", "merge_forward", "ou_me", "user", "Merged and Forwarded Message"),
		mk("om_c1", "om_top", "text", "ou_me", "user", `{"text":"第一行\n第二行"}`),
		mk("om_c2", "om_top", "image", "cli_bot", "app", `{"image_key":"img_child"}`),
		mk("om_c3", "om_top", "merge_forward", "ou_me", "user", "Merged and Forwarded Message"),
		mk("om_c3a", "om_c3", "text", "ou_other", "user", `{"text":"嵌套内容"}`),
	}
	got := s.renderMergeForwardItems("om_top", items)
	for _, w := range []string{
		"**[合并转发] 聊天记录**\n",
		"> **李涛涛**: 第一行\n> 第二行\n",
		"> **呆呆鸟**:\n> ![图片](feishu-res://image/om_top/img_child)\n",
		"> **李涛涛**:\n> **[合并转发] 聊天记录**\n",
		"> > **项目协作者**: 嵌套内容",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "om_c2/") {
		t.Errorf("子消息资源必须用顶层容器 ID 下载:\n%s", got)
	}
	if got := s.renderMergeForwardItems("om_x", nil); got != mergeForwardPlaceholder {
		t.Errorf("无子消息应显示占位，got %q", got)
	}
}

// FetchThreadMessages 遇到合并转发时拉取子消息并缓存（第二次不再请求）
func TestFetchThreadMessages_ExpandsMergeForward(t *testing.T) {
	var tenantCalls, mfCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages/om_mf", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&mfCalls, 1)
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"message_id": "om_mf", "msg_type": "merge_forward", "body": map[string]any{"content": "Merged and Forwarded Message"}},
			map[string]any{"message_id": "om_k1", "upper_message_id": "om_mf", "msg_type": "text",
				"sender": map[string]any{"id": "ou_me", "sender_type": "user"}, "body": map[string]any{"content": `{"text":"转发的话"}`}},
		}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"message_id": "om_mf", "root_id": "om_root", "parent_id": "om_root", "msg_type": "merge_forward", "create_time": "1700000001000",
				"sender": map[string]any{"id": "ou_me", "sender_type": "user"}, "body": map[string]any{"content": "Merged and Forwarded Message"}},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	cfg.Feishu.MyUserID = "ou_me"
	cfg.Feishu.MyUserName = "李涛涛"
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	for round := 0; round < 2; round++ {
		msgs, err := s.FetchThreadMessages("omt_1", "")
		if err != nil {
			t.Fatalf("FetchThreadMessages: %v", err)
		}
		if len(msgs) != 1 || !strings.Contains(msgs[0].Content, "> **李涛涛**: 转发的话") {
			t.Fatalf("round %d 合并转发未展开: %+v", round, msgs)
		}
	}
	if n := atomic.LoadInt32(&mfCalls); n != 1 {
		t.Errorf("合并转发子消息应只拉取一次（之后走缓存），实际 %d 次", n)
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Errorf("必须使用个人身份，tenant calls = %d", n)
	}
}

// 资源占位引用：改写、归属校验
func TestResourceRefs(t *testing.T) {
	content := "a ![图片](feishu-res://image/om_1/img_12) b [📎 x.txt](feishu-res://file/om_1/file_9?name=x.txt)"
	if !ContentHasResource(content, ResTypeImage, "om_1", "img_12") {
		t.Error("应识别 img_12")
	}
	if ContentHasResource(content, ResTypeImage, "om_1", "img_1") {
		t.Error("img_1 是 img_12 的前缀，不应误判为已引用")
	}
	if ContentHasResource(content, ResTypeFile, "om_1", "img_12") {
		t.Error("类型不一致不应匹配")
	}
	if ContentHasResource(content, ResTypeImage, "om_2", "img_12") {
		t.Error("消息 ID 不一致不应匹配")
	}
	got := RewriteResourceRefs(content, func(typ, msgID, key, name string) string {
		return "/r/" + typ + "/" + msgID + "/" + key + "#" + name
	})
	want := "a ![图片](/r/image/om_1/img_12#) b [📎 x.txt](/r/file/om_1/file_9#x.txt)"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// DownloadMessageResource 以用户身份下载，返回二进制与 Content-Type；飞书错误码透出为错误；超限报错
func TestDownloadMessageResource(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0000")
	var gotAuth, gotQuery string
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/messages/om_1/resources/img_ok", func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotQuery = r.Header.Get("Authorization"), r.URL.RawQuery
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_1/resources/img_bad", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, map[string]any{"code": 234003, "msg": "File not in msg."})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_1/resources/img_big", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, MaxResourceBytes+10))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	data, ct, err := s.DownloadMessageResource("om_1", "img_ok", ResTypeImage)
	if err != nil || string(data) != string(png) || ct != "image/png" {
		t.Fatalf("下载失败: err=%v ct=%q len=%d", err, ct, len(data))
	}
	if gotAuth != "Bearer "+testUserAccessToken || gotQuery != "type=image" {
		t.Errorf("请求异常: auth=%q query=%q", gotAuth, gotQuery)
	}
	if _, _, err := s.DownloadMessageResource("om_1", "img_bad", ResTypeImage); err == nil || !strings.Contains(err.Error(), "234003") {
		t.Errorf("飞书错误应透出 code，got %v", err)
	}
	if _, _, err := s.DownloadMessageResource("om_1", "img_big", ResTypeImage); err == nil {
		t.Error("超过大小上限应报错")
	}
	if _, _, err := s.DownloadMessageResource("om_1", "../x", ResTypeImage); err == nil {
		t.Error("非法 key 应报错")
	}
}
