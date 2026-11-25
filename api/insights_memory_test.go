package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/knowledge/knowledgetest"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func TestInsightDistillMemoryPreviewAndCommit(t *testing.T) {
	h, mux, admin, llm, cleanup := setupCC(t)
	defer cleanup()
	const path = "/api/insights/distill-memory"
	const preference = "汇报时先给出摘要和行动项"
	const excerpt = "门禁通过后方可发布"
	h.svc.ConfigureMemory(knowledgetest.SearchFunc(func(_ context.Context, project, user string, scope knowledge.Scope, _ knowledge.Query) (knowledge.Result, error) {
		if len(scope.SourceIDs) != 1 || scope.SourceIDs[0] != "wiki_insight" {
			return knowledge.Result{Coverage: knowledge.CoverageComplete}, nil
		}
		return knowledge.Result{Coverage: knowledge.CoverageComplete, Hits: []knowledge.Chunk{{
			Evidence: knowledge.Evidence{
				Source:   knowledge.Source{ProjectID: project, OpenID: user, SourceID: "wiki_insight", Type: "wiki"},
				RecordID: "wiki_insight", URL: "https://team.feishu.cn/wiki/wiki_insight", Version: knowledge.Version{Digest: "version1"},
			},
			Fields: map[string]string{"text": excerpt},
		}}}, nil
	}), service.ConservativeMemoryContentScreen)
	llm.replies = []string{
		textReply("```json\n" + `{"target":"personal","kind":"output_format","text":"` + preference + `"}` + "\n```"),
		textReply(`{"target":"project","kind":"preference","text":"类型与目标不匹配"}`),
	}

	w := do(mux, http.MethodPost, path, `{"mode":"preview","question":"汇报可以怎么组织？","answer":"先给摘要，再列行动项。"}`, admin)
	if w.Code != http.StatusOK || getPath(t, w, "data", "target") != "personal" ||
		getPath(t, w, "data", "kind") != "output_format" || getPath(t, w, "data", "text") != preference {
		t.Fatalf("unexpected preview: %d %s", w.Code, w.Body)
	}
	if items, err := h.svc.Memory().PersonalItems(context.Background(), service.ActorFromUser(h.assumeUser)); err != nil || len(items) != 0 {
		t.Fatalf("preview should not persist personal memory: %+v, %v", items, err)
	}
	w = do(mux, http.MethodPost, path, `{"mode":"preview","answer":"项目决策"}`, admin)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("invalid model draft accepted: %d %s", w.Code, w.Body)
	}

	w = do(mux, http.MethodPost, path, `{"mode":"commit","target":"personal","kind":"output_format","text":"`+preference+`"}`, admin)
	if w.Code != http.StatusOK || getPath(t, w, "data", "text") != preference {
		t.Fatalf("personal commit failed: %d %s", w.Code, w.Body)
	}
	items, err := h.svc.Memory().PersonalItems(context.Background(), service.ActorFromUser(h.assumeUser))
	if err != nil || len(items) != 1 || items[0].Text != preference || items[0].ExpiresAt != nil {
		t.Fatalf("personal memory did not persist with no expiry: %+v, %v", items, err)
	}
	w = do(mux, http.MethodPost, path, `{"mode":"commit","target":"personal","kind":"draft","text":"访问密码需要留存"}`, admin)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("personal commit bypassed content screening: %d %s", w.Code, w.Body)
	}
	const verifiedSource = `,"sources":[{"kind":"wiki","source_id":"wiki_insight"}]`
	for _, sources := range []string{"", `,"sources":[{"kind":"list","source_id":"lst1"}]`, verifiedSource} {
		w = do(mux, http.MethodPost, path, `{"mode":"commit","target":"project","kind":"decision","text":"启用新流程"`+sources+`}`, admin)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "绑定具体来源") ||
			!strings.Contains(w.Body.String(), "个人记忆") || !strings.Contains(w.Body.String(), "知识记忆") {
			t.Fatalf("expected useful source validation error: %d %s", w.Code, w.Body)
		}
	}
	w = do(mux, http.MethodPost, path, `{"mode":"commit","target":"project","kind":"rule","text":"`+excerpt+`"`+verifiedSource+`}`, admin)
	if w.Code != http.StatusOK || getPath(t, w, "data", "status") != "candidate" {
		t.Fatalf("verified excerpt should create an unreviewed candidate: %d %s", w.Code, w.Body)
	}
	llm.mu.Lock()
	defer llm.mu.Unlock()
	if len(llm.bodies) != 2 || !strings.Contains(llm.bodies[0], "纯状态日志") || !strings.Contains(llm.bodies[0], "先给摘要") {
		t.Fatalf("only preview should call AI with the question/answer: %v", llm.bodies)
	}
}

func TestInsightAgentUsesOnlyVisibleTemplateSummaries(t *testing.T) {
	h, mux, admin, llm, cleanup := setupCC(t)
	defer cleanup()
	other := &model.Project{Name: "Other", GroupChatID: "oc_template_summary_other"}
	if err := h.svc.SaveProject(service.ActorFromUser(h.assumeUser), other); err != nil {
		t.Fatal(err)
	}
	for _, tpl := range []struct{ project, owner, name string }{
		{"default", h.assumeUser.OpenID, "本项目的模板"},
		{"default", "ou_other", "他人的私有模板"},
		{other.ID, h.assumeUser.OpenID, "其他项目的模板"},
	} {
		_, err := h.svc.SaveInsightTemplateDraft(tpl.project, "Project", tpl.owner, "Owner", "",
			tpl.name, "按负责人汇总", "私有提示词", "<p>模板源码</p>")
		if err != nil {
			t.Fatal(err)
		}
	}
	llm.replies = []string{textReply("## 项目进度\n\n按负责人汇总。")}
	w := do(mux, http.MethodPost, "/api/insights/chat", `{"text":"项目进度怎么样？","lens":"pm"}`, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("chat failed: %d %s", w.Code, w.Body)
	}
	llm.mu.Lock()
	defer llm.mu.Unlock()
	if len(llm.bodies) != 1 {
		t.Fatalf("expected one model request, got %d", len(llm.bodies))
	}
	for _, want := range []string{"本项目的模板", "按负责人汇总", "published_scope"} {
		if !strings.Contains(llm.bodies[0], want) {
			t.Errorf("model request missing %q", want)
		}
	}
	for _, hidden := range []string{"他人的私有模板", "其他项目的模板", "私有提示词", "模板源码", "owner_open_id"} {
		if strings.Contains(llm.bodies[0], hidden) {
			t.Errorf("model request exposed %q", hidden)
		}
	}
}
