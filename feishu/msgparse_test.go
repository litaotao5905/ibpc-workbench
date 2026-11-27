package feishu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读取测试数据 %s 失败: %v", name, err)
	}
	return string(b)
}

// 三个真实样例：testdata/*.json 为飞书消息接口 data.items[0].body.content 原文（只含普通对话文本，无密钥）
func TestParseMessageContent_CardSamples(t *testing.T) {
	cases := []struct {
		name        string
		file        string
		wantEqual   string
		wantPrefix  string
		contains    []string
		notContains []string
	}{
		{
			name: "JSON 2.0 markdown 卡片完整输出",
			file: "card_v2.json",
			contains: []string{
				"OAuth 20029 已修好（补丁见附件 `ibpc-workbench_oauth-20029_fix.patch`）",
				"## 一、OAuth 20029",
				"| 项 | 结果 |",
				"| `node --check web/app.js` | 通过 |",
				"## 三、UI/UE 重构方案（待你确认）",
				// 样例末尾文字
				"你回复「确认」加上主色，我就开始做。",
			},
			notContains: []string{cardDegradedMarker, cardFetchFailedText},
		},
		{
			name:       "JSON 1.0 状态卡（div/hr/table/note/action）",
			file:       "card_v1_status.json",
			wantPrefix: "**✅ Claude Code · 运行结束**",
			contains: []string{
				"**模型** Opus 5.5 · 计费 2.5 倍",
				"**状态** ✅ 运行结束 · 耗时 3分29秒",
				"**后台与协作** 1/1",
				"\n\n---\n\n",
				// 表头取 display_name
				"| 任务 | 状态 | 耗时 | 模型 | 费用 | 进展 | 类型 |",
				"| --- | --- | --- | --- | --- | --- | --- |",
				// options 类型取 text
				"| 下载源码包、BUGS 与交接手册 | 已完成 | 1s | — | — |",
				"后台命令 |",
				"本周额度 ¥700 + 额度卡 1 张 ¥1,000 = ¥1,700",
				// 样例末尾文字（note 最后一条可读文字）
				"本轮已结束，可直接在话题里继续对话",
			},
			notContains: []string{
				"8561d288-df17-4c96-8aa3-90200d9c6d5c", // 内部会话 ID 行被过滤
				"🧠 模型", "💡 帮助",                         // 按钮文字忽略
				cardDegradedMarker,
			},
		},
		{
			name:        "默认降级内容标注获取失败",
			file:        "card_degraded.json",
			wantEqual:   cardFetchFailedText,
			notContains: []string{cardDegradedMarker},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseMessageContent("interactive", readTestdata(t, tc.file))
			if tc.wantEqual != "" && got != tc.wantEqual {
				t.Fatalf("got %q, want %q", got, tc.wantEqual)
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(got, tc.wantPrefix) {
				t.Fatalf("missing prefix %q in:\n%s", tc.wantPrefix, got)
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
		})
	}
}

func TestParseInteractiveCard_Components(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		contains    []string
		notContains []string
	}{
		{
			name: "折叠面板全部展开 + 分栏 + div.fields + note + 图片",
			raw: `{"schema":"2.0","header":{"title":{"tag":"plain_text","content":"阶段报告"},"subtitle":{"tag":"plain_text","content":"第 3 轮"}},
				"body":{"elements":[
					{"tag":"collapsible_panel","expanded":false,"header":{"title":{"tag":"markdown","content":"思考过程"}},
					 "elements":[{"tag":"markdown","content":"先读代码再改"},{"tag":"markdown","content":"面板第二段"}]},
					{"tag":"column_set","columns":[
						{"tag":"column","elements":[{"tag":"markdown","content":"左栏内容"}]},
						{"tag":"column","elements":[{"tag":"div","text":{"tag":"plain_text","content":"右栏文字"}}]}]},
					{"tag":"div","fields":[{"is_short":true,"text":{"tag":"lark_md","content":"**字段A** 1"}},{"is_short":true,"text":{"tag":"lark_md","content":"**字段B** 2"}}]},
					{"tag":"img","img_key":"img_x","alt":{"tag":"plain_text","content":""}},
					{"tag":"note","elements":[{"tag":"plain_text","content":"备注一"},{"tag":"img","img_key":"img_y"}]},
					{"tag":"custom_unknown","text":{"tag":"plain_text","content":"未知组件文字"}},
					{"tag":"button","text":{"tag":"plain_text","content":"按钮文字"}}
				]}}`,
			contains: []string{
				"**阶段报告 · 第 3 轮**",
				"**思考过程**", "先读代码再改", "面板第二段",
				"左栏内容", "右栏文字",
				"**字段A** 1\n**字段B** 2",
				"[图片]", "备注一", "未知组件文字",
			},
			notContains: []string{"按钮文字"},
		},
		{
			name:        "i18n_elements 与 font 标签清理",
			raw:         `{"i18n_header":{"zh_cn":{"title":{"tag":"plain_text","content":"中文标题"}}},"i18n_elements":{"zh_cn":[{"tag":"markdown","content":"<font color='green'>通过</font> <at id=all></at>"}]}}`,
			contains:    []string{"**中文标题**", "通过 @所有人"},
			notContains: []string{"<font", "</at>"},
		},
		{
			name:     "只有按钮的卡片",
			raw:      `{"elements":[{"tag":"action","actions":[{"tag":"button","text":{"tag":"plain_text","content":"确认"}}]}]}`,
			contains: []string{cardEmptyText},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseInteractiveCard(tc.raw)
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
		})
	}
}

func TestParseMessageContent_PostAndBasicTypes(t *testing.T) {
	post := `{"title":"标题","content":[
		[{"tag":"text","text":"第一段 "},{"tag":"at","user_id":"ou_1","user_name":"张三"},{"tag":"a","href":"https://example.com/doc","text":"文档"}],
		[{"tag":"img","image_key":"img_1"},{"tag":"media","file_key":"f_1"},{"tag":"emotion","emoji_type":"SMILE"}],
		[{"tag":"code_block","language":"GO","text":"fmt.Println(1)\n"}],
		[{"tag":"hr"}],
		[{"tag":"md","text":"**md 段落**"}],
		[{"tag":"text","text":"最后一段"}]
	]}`
	cases := []struct {
		name     string
		msgType  string
		raw      string
		want     string
		contains []string
	}{
		{name: "text", msgType: "text", raw: `{"text":"你好\n第二行"}`, want: "你好\n第二行"},
		{name: "file", msgType: "file", raw: `{"file_key":"file_1","file_name":"方案.docx"}`, want: "[📎 方案.docx](feishu-res://file/_/file_1?name=%E6%96%B9%E6%A1%88.docx)"},
		{name: "image", msgType: "image", raw: `{"image_key":"img_1"}`, want: "![图片](feishu-res://image/_/img_1)"},
		{name: "post 全部段落与标签", msgType: "post", raw: post, contains: []string{
			"### 标题",
			"第一段 **@张三** [文档](https://example.com/doc)",
			"![图片](feishu-res://image/_/img_1)[视频] [📎 视频文件](feishu-res://file/_/f_1)[SMILE]",
			"```go\nfmt.Println(1)\n```",
			"\n\n---\n\n",
			"**md 段落**",
			"最后一段",
		}},
		{name: "post zh_cn 包装", msgType: "post", raw: `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"甲"}],[{"tag":"text","text":"乙"}]]}}`, want: "甲\n乙"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseMessageContent(tc.msgType, tc.raw)
			if tc.want != "" && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for _, w := range tc.contains {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in:\n%s", w, got)
				}
			}
		})
	}
}

func TestCardTemplate(t *testing.T) {
	for raw, want := range map[string]string{
		`{"header":{"template":"green"},"i18n_header":{"zh_cn":{"template":"red"}}}`: "green",
		`{"header":{},"i18n_header":{"zh_cn":{},"en_us":{"template":"orange"}}}`:     "orange",
		`{"i18n_header":{"ja_jp":{"template":"grey"}}}`:                              "grey",
		`{"header":{}}`: "blue",
		`invalid`:       "blue",
	} {
		if got := cardTemplate(raw); got != want {
			t.Errorf("cardTemplate(%s) = %q, want %q", raw, got, want)
		}
	}
}
