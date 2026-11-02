package feishu

import (
	"strings"
	"testing"
)

func TestParsePostContent_DirectRoot(t *testing.T) {
	raw := `{"title":"【DEV-003】DEV-003 我的蓝筹-填写","content":[[{"tag":"text","text":"📌 【开发编号】：DEV-003\n","style":[]}],[{"tag":"a","href":"https://feishu.cn/docx/123","text":"📄 凭据文档","style":[]}],[{"tag":"code_block","text":"ssh user@host"}]]}`

	title, body := parsePostContent(raw)
	if title != "【DEV-003】DEV-003 我的蓝筹-填写" {
		t.Fatalf("unexpected title: %s", title)
	}
	if !strings.Contains(body, "📌 【开发编号】：DEV-003") {
		t.Fatalf("missing text: %s", body)
	}
	if !strings.Contains(body, "[📄 凭据文档](https://feishu.cn/docx/123)") {
		t.Fatalf("missing link markdown: %s", body)
	}
	if !strings.Contains(body, "```\nssh user@host\n```") {
		t.Fatalf("missing code block: %s", body)
	}

	content := parseMessageContent("post", raw)
	if !strings.HasPrefix(content, "### 【DEV-003】DEV-003 我的蓝筹-填写") {
		t.Fatalf("expected title heading, got: %s", content)
	}
}

func TestParsePostContent_ZhCN(t *testing.T) {
	raw := `{"zh_cn":{"title":"任务讨论","content":[[{"tag":"text","text":"你好呆呆鸟"}]]}}`

	title, body := parsePostContent(raw)
	if title != "任务讨论" {
		t.Fatalf("unexpected title: %s", title)
	}
	if !strings.Contains(body, "你好呆呆鸟") {
		t.Fatalf("missing text: %s", body)
	}
}

func TestParseInteractiveCard_FilterSessionID(t *testing.T) {
	raw := `{"title":"✅ Claude Code · 运行结束","elements":[[{"tag":"text","text":"模型"},{"tag":"text","text":" Opus 5.5"}],[{"tag":"note","elements":[{"tag":"text","text":"本周额度 ¥700"},{"tag":"text","text":"本轮已结束，可直接在话题里继续对话"},{"tag":"text","text":"会话 d311fc5d-1a47-438a-b95c-58d3b55a61b2"}]}]]}`

	content := parseInteractiveCard(raw)
	if strings.Contains(content, "d311fc5d-1a47-438a-b95c-58d3b55a61b2") {
		t.Fatalf("content should not contain session ID, got: %s", content)
	}
	if strings.Contains(content, "会话 ") {
		t.Fatalf("content should not contain '会话 ', got: %s", content)
	}
	if !strings.Contains(content, "本周额度 ¥700") {
		t.Fatalf("content should contain quota info, got: %s", content)
	}
	if !strings.Contains(content, "本轮已结束，可直接在话题里继续对话") {
		t.Fatalf("content should contain completion notice, got: %s", content)
	}
	// 不再拆分「思考过程」，所有行都直接输出到正文
	if !strings.Contains(content, "模型 Opus 5.5") {
		t.Fatalf("content should contain model line, got: %s", content)
	}
	if !strings.HasPrefix(content, "**✅ Claude Code · 运行结束**") {
		t.Fatalf("content should start with bold title, got: %s", content)
	}
}

// 话题标题不再按 20 字硬截断：「【DEV-003】」前缀 + 20 字主题必须完整保留，超长才在 80 字处截断加「…」
func TestExtractTopicTitle_NotClippedAt20(t *testing.T) {
	var it rawFeishuMessage
	it.MsgType = "post"
	it.Body.Content = `{"title":"【DEV-003】我的蓝筹填写与保存设计评审第二轮方案确认","content":[[{"tag":"text","text":"正文"}]]}`
	title, _ := extractTopicTitleAndContent(it)
	if title != "【DEV-003】我的蓝筹填写与保存设计评审第二轮方案确认" {
		t.Fatalf("post 标题被截断: %q", title)
	}

	it.MsgType = "text"
	long := strings.Repeat("长", 100)
	it.Body.Content = `{"text":"` + long + `\n第二行"}`
	title, content := extractTopicTitleAndContent(it)
	if want := strings.Repeat("长", topicTitleMaxRunes) + "…"; title != want {
		t.Fatalf("超长标题应截断到 %d 字加省略号，得到 %d 字", topicTitleMaxRunes, len([]rune(title)))
	}
	if !strings.HasPrefix(content, long) {
		t.Fatalf("正文不应被截断")
	}
}
