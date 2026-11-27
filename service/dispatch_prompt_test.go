package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestDispatchPromptDraft_AIGeneratedJSONTitleAndPreservesIDs(t *testing.T) {
	svc, store := newMockService(t)
	var seenPrompt string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []ChatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			if m.Role == "user" {
				seenPrompt = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		// Test fenced JSON, oversized title (>20 runes) clamped cleanly, and missing rec_B repaired
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{
					"content": "```json\n{\"title\":\"这是一个超过二十个字的超级冗长会话标题测试截取逻辑\",\"prompt\":\"【协同请求】请帮我核对筛选条件与导出枚举（rec_A）（recXXXX，表 tblXXXX），先从列表接口排查。\"}\n```",
				},
			}},
		})
	}))
	defer remote.Close()

	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "k", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	snaps := []model.SnapshotItem{
		{
			ListID: "list_bug", ListName: "问题清单", TableID: "tblBUG", RecordID: "rec_A",
			Title:  "筛选条件未同步",
			Fields: map[string]string{"模块": "我的蓝筹", "问题描述": "切换分页后筛选状态丢失"},
			Links:  map[string]string{"设计文档": "https://feishu.cn/docx/doxSpec1"},
		},
		{
			ListID: "list_bug", ListName: "问题清单", TableID: "tblBUG", RecordID: "rec_B",
			Title:  "导出枚举异常",
			Fields: map[string]string{"问题描述": "状态导出成了 pending"},
		},
	}

	res := svc.BuildDispatchPromptDraft(context.Background(), testMemberA, snaps, "", "generate")
	if !res.AIUsed || res.ItemCount != 2 {
		t.Fatalf("expected AIUsed=true and ItemCount=2, got %+v", res)
	}
	if len([]rune(res.Title)) == 0 || len([]rune(res.Title)) > 20 {
		t.Fatalf("expected title 1..20 runes, got %d (%q)", len([]rune(res.Title)), res.Title)
	}
	if strings.Contains(res.Prompt, "【") || strings.Contains(res.Prompt, "】") || strings.Contains(res.Prompt, "recXXXX") || strings.Contains(res.Prompt, "tblXXXX") {
		t.Fatalf("sanitized prompt should strip 【...】 and placeholders: %s", res.Prompt)
	}
	for _, want := range []string{"rec_A", "rec_B", "tblBUG"} {
		if !strings.Contains(res.Prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, res.Prompt)
		}
	}
	if !strings.Contains(seenPrompt, "https://feishu.cn/docx/doxSpec1") {
		t.Fatalf("AI context should pass link URLs: %s", seenPrompt)
	}
}

func TestDispatchPromptDraft_FallbackWithoutAIConfig(t *testing.T) {
	svc, _ := newMockService(t)
	snaps := []model.SnapshotItem{
		{
			ListID: "dev", ListName: "开发清单", TableID: "tblDEV", RecordID: "rec_001",
			Code: "DEV-001", Title: "我的蓝筹-填写",
			Fields: map[string]string{"问题描述": "行内编辑与草稿保存"},
			Links:  map[string]string{"FS功能文档": "https://feishu.cn/docx/doxFS1"},
		},
	}
	res := svc.BuildDispatchPromptDraft(context.Background(), testAdmin, snaps, "", "")
	if res.AIUsed {
		t.Fatalf("expected AIUsed=false without AI config")
	}
	for _, want := range []string{"DEV-001", "rec_001", "tblDEV", "https://feishu.cn/docx/doxFS1"} {
		if !strings.Contains(res.Prompt, want) {
			t.Fatalf("fallback missing %q: %s", want, res.Prompt)
		}
	}
	for _, bad := range []string{"【", "】", "📌", "李涛涛", "发起人"} {
		if strings.Contains(res.Prompt, bad) {
			t.Fatalf("fallback contains %q: %s", bad, res.Prompt)
		}
	}
}

func TestDispatchTask_SavesJSONSnapshotAndUnstructuredMessage(t *testing.T) {
	svc, store := newMockService(t)
	def, err := svc.CreateList(testAdmin, ListDefInput{Name: "问题清单", URL: "https://x.feishu.cn/base/basQQQQQQQQQQQQQQ?table=tblQgr1L0PEBDs5o"})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitListSync(def.ID, 5*time.Second)
	if err := store.SaveListData(def.ID,
		[]model.ListField{{Name: "标题", Type: 1, Primary: true}, {Name: "截图", Type: 17}},
		[]model.ListRecord{
			{
				RecordID:         "rec_q1",
				LastModifiedTime: 1730000000000,
				Fields:           map[string]string{"标题": "保存报错", "截图": "err.png"},
				Links:            map[string]string{"相关文档": "https://feishu.cn/docx/doxQ1"},
				Images:           map[string][]model.ListImage{"截图": {{Name: "err.png", URL: "https://open.feishu.cn/open-apis/drive/v1/medias/tok1/download"}}},
			},
		}, time.Now()); err != nil {
		t.Fatal(err)
	}

	conv, msg, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		SourceItems:       []model.SourceItem{{ListID: def.ID, RecordID: "rec_q1"}},
		ConversationTitle: "保存报错排查",
		InitialPrompt:     "请帮我排查下保存报错（rec_q1，表 tblQgr1L0PEBDs5o）。",
		AttachDevProfile:  true,
	})
	if err != nil {
		t.Fatalf("DispatchTask failed: %v", err)
	}
	if strings.Contains(msg.Content, "{") || strings.Contains(msg.Content, "私密") {
		t.Fatalf("outgoing message should not contain raw JSON or sensitive words: %s", msg.Content)
	}
	if !strings.Contains(msg.Content, "开发连接信息见文档：") {
		t.Fatalf("local initial message should include doc ID reference when attach_dev_profile=true: %s", msg.Content)
	}

	snap, err := svc.GetConversationSnapshot(conv.ID, testAdmin.OpenID, true)
	if err != nil || snap == nil || len(snap.Items) != 1 {
		t.Fatalf("expected persisted snapshot for %s, got %+v err=%v", conv.ID, snap, err)
	}
	it := snap.Items[0]
	if it.RecordID != "rec_q1" || it.AppToken != "basQQQQQQQQQQQQQQ" || it.TableID != "tblQgr1L0PEBDs5o" {
		t.Fatalf("unexpected snapshot metadata: %+v", it)
	}
	if it.Fields["标题"] != "保存报错" || it.Links["相关文档"] != "https://feishu.cn/docx/doxQ1" || len(it.Images["截图"]) != 1 {
		t.Fatalf("snapshot did not retain full rich fields: %+v", it)
	}
}
