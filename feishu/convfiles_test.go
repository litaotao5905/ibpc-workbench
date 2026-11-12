package feishu

import (
	"testing"
	"time"
)

func TestNormalizeFeishuDocURL(t *testing.T) {
	cases := []struct{ in, want, typ string }{
		{"https://u0vocx8xrmg.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d?from=x#part", "https://u0vocx8xrmg.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d", "docx"},
		{"HTTP://ABC.Feishu.CN/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd/", "https://abc.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd", "wiki"},
		{"https://a.feishu.cn/base/LJ5rbQrLKa4cBBsLqElcDIgXn0f?table=tbl1&view=v", "https://a.feishu.cn/base/LJ5rbQrLKa4cBBsLqElcDIgXn0f", "bitable"},
		{"https://a.larksuite.com/sheets/HHNGspjwDh3HYXtzB6UcNlI8nwZ", "https://a.larksuite.com/sheets/HHNGspjwDh3HYXtzB6UcNlI8nwZ", "sheet"},
		{"https://a.feishu.net/slides/AbCdEfGh12345", "https://a.feishu.net/slides/AbCdEfGh12345", "slides"},
		{"https://a.feishu.cn/mindnotes/AbCdEfGh12345", "https://a.feishu.cn/mindnotes/AbCdEfGh12345", "mindnote"},
		{"https://a.feishu.cn/file/AbCdEfGh12345", "https://a.feishu.cn/file/AbCdEfGh12345", "file"},
		{"https://a.feishu.cn/docs/AbCdEfGh12345.", "https://a.feishu.cn/docs/AbCdEfGh12345", "doc"},
	}
	for _, c := range cases {
		got, typ, ok := NormalizeFeishuDocURL(c.in)
		if !ok || got != c.want || typ != c.typ {
			t.Errorf("%s → %q %q %v, want %q %q", c.in, got, typ, ok, c.want, c.typ)
		}
	}
	for _, bad := range []string{
		"https://example.com/docx/AbCdEfGh12345",
		"https://feishu.cn.evil.com/docx/AbCdEfGh12345",
		"https://a.feishu.cn/drive/home",
		"https://a.feishu.cn/drive/folder/OXPAfFifiliyPzdLOBucAN6wnw3",
		"https://a.feishu.cn/docx/short",
		"https://a.feishu.cn/wiki/settings/AbCdEfGh12345",
		"javascript:alert(1)//a.feishu.cn/docx/AbCdEfGh12345",
		"https://user@a.feishu.cn/docx/AbCdEfGh12345",
	} {
		if _, _, ok := NormalizeFeishuDocURL(bad); ok {
			t.Errorf("%s 不应识别为飞书文档", bad)
		}
	}
}

func TestExtractMessageFiles(t *testing.T) {
	content := "见文档 [设计稿 V0.2](https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d?from=im)，以及" +
		"https://a.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd文档里，重复 https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d#x 。" +
		"\n![图片](feishu-res://image/om_1/img_v3_abc)\n[📎 方案 说明.pdf](feishu-res://file/om_1/file_v3_x?name=%E6%96%B9%E6%A1%88+%E8%AF%B4%E6%98%8E.pdf)" +
		"\n非飞书 https://github.com/x/y"
	got := ExtractMessageFiles(content)
	if len(got) != 4 {
		t.Fatalf("识别数 = %d, %+v", len(got), got)
	}
	if got[0].Kind != ConvFileImage || got[0].Type != "image" || got[0].ResKey != "img_v3_abc" {
		t.Errorf("图片 = %+v", got[0])
	}
	if got[1].Kind != ConvFileFile || got[1].Type != "pdf" || got[1].Name != "方案 说明.pdf" || got[1].ResMsgID != "om_1" {
		t.Errorf("附件 = %+v", got[1])
	}
	if got[2].URL != "https://a.feishu.cn/docx/PKPgdx4BloGgxQxch9Ec8Jdrn7d" || got[2].Name != "设计稿 V0.2" || got[2].Type != "docx" {
		t.Errorf("docx = %+v", got[2])
	}
	if got[3].URL != "https://a.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd" || got[3].Type != "wiki" || got[3].Name != "" {
		t.Errorf("wiki = %+v", got[3])
	}
}

func TestCollectConversationFiles_DedupeAndOrder(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	msgs := []FileSourceMessage{
		{ID: "m1", SenderName: "张三", Content: "[需求](https://a.feishu.cn/docx/AbCdEfGh12345)", CreatedAt: t0},
		{ID: "m2", SenderName: "李四", Content: "[📎 数据.xlsx](feishu-res://file/om_2/file_k?name=%E6%95%B0%E6%8D%AE.xlsx)", CreatedAt: t0.Add(time.Minute)},
		{ID: "m3", SenderName: "王五", Content: "再看 https://A.feishu.cn/docx/AbCdEfGh12345?x=1", CreatedAt: t0.Add(2 * time.Minute)},
		{ID: "m4", SenderName: "呆呆鸟", Content: "![图片](feishu-res://image/om_4/img_k)", CreatedAt: t0.Add(2 * time.Minute)},
		{ID: "m5", SenderName: "无", Content: "纯文字", CreatedAt: t0.Add(3 * time.Minute)},
	}
	got := CollectConversationFiles(msgs)
	if len(got) != 3 {
		t.Fatalf("条目数 = %d, %+v", len(got), got)
	}
	// m3 与 m4 同一时间：后出现的 m4 在前
	if got[0].MessageID != "m4" || got[0].Kind != ConvFileImage {
		t.Errorf("第 1 条 = %+v", got[0])
	}
	d := got[1]
	if d.Kind != ConvFileLink || d.MessageID != "m3" || d.SenderName != "王五" || d.Occurrences != 2 || d.Name != "需求" || !d.CreatedAt.Equal(t0.Add(2*time.Minute)) {
		t.Errorf("合并后的链接 = %+v（应取最近一次的时间/发送人/消息，保留名称）", d)
	}
	if got[2].Type != "excel" || got[2].Name != "数据.xlsx" {
		t.Errorf("附件 = %+v", got[2])
	}
	if CollectConversationFiles(nil) != nil {
		t.Error("无消息应返回空")
	}
}

func TestFileTypeByName(t *testing.T) {
	for name, want := range map[string]string{"a.PDF": "pdf", "b.xlsx": "excel", "c.png": "image", "d.pptx": "ppt", "e.docx": "word", "f.zip": "zip", "g": "file"} {
		if got := fileTypeByName(name); got != want {
			t.Errorf("%s → %s, want %s", name, got, want)
		}
	}
}
