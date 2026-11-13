package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeLLM 按脚本依次返回模型回复；记录每次收到的请求体
type fakeLLM struct {
	mu      sync.Mutex
	replies []string
	bodies  []string
}

func (f *fakeLLM) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.bodies = append(f.bodies, string(b))
		if len(f.replies) == 0 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"好的"}}]}`))
			return
		}
		r0 := f.replies[0]
		f.replies = f.replies[1:]
		_, _ = w.Write([]byte(r0))
	}
}

func toolCallReply(id, name string, args any) string {
	a, _ := json.Marshal(args)
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
		"role": "assistant", "content": "",
		"tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(a)}}},
	}}}})
	return string(b)
}

func textReply(s string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": s}}}})
	return string(b)
}

func setupCC(t *testing.T) (*Handler, *http.ServeMux, *http.Cookie, *fakeLLM, func()) {
	h, mux, cleanup := setupTestServer(t)
	admin := mockAdminCookie(t, mux)
	f := &fakeLLM{}
	srv := httptest.NewServer(f.handler())
	if w := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"`+srv.URL+`/v1","api_key":"sk-cc-secret-1234","model":"deepseek-v4.1-flash"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("配置 AI 失败: %s", w.Body.String())
	}
	return h, mux, admin, f, func() { srv.Close(); cleanup() }
}

func ccItemIDs(t *testing.T, w *httptest.ResponseRecorder) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	items, _ := getPath(t, w, "data", "items").([]any)
	for _, x := range items {
		m := x.(map[string]any)
		out[m["id"].(string)] = m
	}
	return out
}

func TestConfigCenter_CatalogByRole(t *testing.T) {
	h, mux, admin, _, cleanup := setupCC(t)
	defer cleanup()
	w := do(mux, http.MethodGet, "/api/config-center/catalog", "", admin)
	if w.Code != http.StatusOK {
		t.Fatalf("目录失败: %d %s", w.Code, w.Body.String())
	}
	ids := ccItemIDs(t, w)
	for _, id := range []string{"sys.feishu", "sys.ai", "sys.members", "proj.lists", "me.dev", "me.feishu"} {
		if ids[id] == nil {
			t.Fatalf("管理员应能看到 %s: %s", id, w.Body.String())
		}
	}
	if ids["sys.ai"]["state"] != "ok" || getPath(t, w, "data", "ai_ready") != true {
		t.Fatalf("AI 已配置应为 ok: %v", ids["sys.ai"])
	}
	if ids["me.feishu"]["writable"] != false {
		t.Fatal("飞书个人授权只能在页面完成")
	}

	member := memberCookie(t, h, testMemberOne, "成员一")
	w = do(mux, http.MethodGet, "/api/config-center/catalog", "", member)
	ids = ccItemIDs(t, w)
	for _, id := range []string{"sys.feishu", "sys.ai", "sys.members"} {
		if ids[id] != nil {
			t.Fatalf("成员不应看到 %s", id)
		}
	}
	if ids["me.dev"] == nil || ids["me.dev"]["state"] != "todo" {
		t.Fatalf("成员应看到自己的开发机（未配置）: %v", ids["me.dev"])
	}
	if ids["proj.lists"] != nil && ids["proj.lists"]["writable"] != false {
		t.Fatal("成员不能改菜单")
	}
}

func TestConfigCenter_ChatProposeApplyRevert(t *testing.T) {
	h, mux, admin, f, cleanup := setupCC(t)
	defer cleanup()
	f.replies = []string{
		toolCallReply("c1", "read_config", map[string]any{"item_id": "sys.ai"}),
		toolCallReply("c2", "propose_change", map[string]any{"item_id": "sys.ai", "action": "update",
			"patch": map[string]any{"model": "deepseek-v4.1-pro", "api_key": "sk-leaked-by-ai"}, "summary": "模型改为 pro"}),
		textReply("已生成提议，请确认。"),
	}
	w := do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"把模型换成 pro"}]}`, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("对话失败: %d %s", w.Code, w.Body.String())
	}
	props, _ := getPath(t, w, "data", "proposals").([]any)
	if len(props) != 1 || str(getPath(t, w, "data", "reply")) != "已生成提议，请确认。" {
		t.Fatalf("应有 1 条提议: %s", w.Body.String())
	}
	p := props[0].(map[string]any)
	if slots, _ := p["secret_slots"].([]any); len(slots) != 1 || slots[0] != "api_key" {
		t.Fatalf("AI 填的密钥应被剔除并改为让用户填写: %v", p)
	}
	if strings.Contains(w.Body.String(), "sk-leaked") {
		t.Fatal("提议里不应出现 AI 填的密钥")
	}
	for _, b := range f.bodies {
		if strings.Contains(b, "sk-cc-secret") {
			t.Fatal("发给模型的内容不应包含真实密钥")
		}
	}
	if !strings.Contains(f.bodies[0], `"tools"`) || !strings.Contains(f.bodies[0], "propose_change") {
		t.Fatal("应带工具定义")
	}
	if c := h.svc.GetAIConfigView(); c.Model != "deepseek-v4.1-flash" {
		t.Fatal("确认前不应写入")
	}
	pid := p["id"].(string)

	// 其他人不能确认
	member := memberCookie(t, h, testMemberOne, "成员一")
	if w := do(mux, http.MethodPost, "/api/config-center/proposals/"+pid+"/apply", `{"confirm":true}`, member); w.Code != http.StatusForbidden {
		t.Fatalf("他人确认应 403: %d", w.Code)
	}
	// 高风险需要二次确认
	if w := do(mux, http.MethodPost, "/api/config-center/proposals/"+pid+"/apply", `{}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("未二次确认应 400: %d %s", w.Code, w.Body.String())
	}
	w = do(mux, http.MethodPost, "/api/config-center/proposals/"+pid+"/apply", `{"confirm":true,"secrets":{"api_key":"sk-new-9999"}}`, admin)
	if w.Code != http.StatusOK || getPath(t, w, "code") != float64(0) {
		t.Fatalf("确认失败: %s", w.Body.String())
	}
	if c := h.svc.GetAIConfigView(); c.Model != "deepseek-v4.1-pro" || c.KeyHint != "****9999" {
		t.Fatalf("应写入新模型与用户填写的密钥: %+v", c)
	}
	if w := do(mux, http.MethodPost, "/api/config-center/proposals/"+pid+"/apply", `{"confirm":true}`, admin); w.Code != http.StatusNotFound {
		t.Fatal("提议只能确认一次")
	}

	// 变更记录：不含密钥明文
	w = do(mux, http.MethodGet, "/api/config-center/logs", "", admin)
	changes, _ := getPath(t, w, "data", "changes").([]any)
	if len(changes) != 1 || strings.Contains(w.Body.String(), "sk-new-9999") {
		t.Fatalf("变更记录不对: %s", w.Body.String())
	}
	cid := changes[0].(map[string]any)["id"].(string)
	if w := do(mux, http.MethodGet, "/api/config-center/logs", "", member); strings.Contains(w.Body.String(), cid) {
		t.Fatal("成员不应看到他人的变更记录")
	}

	// 撤销：生成反向提议，确认后模型恢复、密钥保持
	w = do(mux, http.MethodPost, "/api/config-center/logs/"+cid+"/revert", `{}`, admin)
	rp, _ := getPath(t, w, "data", "proposal").(map[string]any)
	if rp == nil {
		t.Fatalf("撤销提议失败: %s", w.Body.String())
	}
	w = do(mux, http.MethodPost, "/api/config-center/proposals/"+rp["id"].(string)+"/apply", `{"confirm":true}`, admin)
	if getPath(t, w, "code") != float64(0) {
		t.Fatalf("撤销确认失败: %s", w.Body.String())
	}
	if c := h.svc.GetAIConfigView(); c.Model != "deepseek-v4.1-flash" || c.KeyHint != "****9999" {
		t.Fatalf("撤销后模型应恢复、密钥不变: %+v", c)
	}
	if w := do(mux, http.MethodPost, "/api/config-center/logs/"+cid+"/revert", `{}`, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("已撤销的不能再撤销: %d", w.Code)
	}
}

func TestConfigCenter_MemberPersonalConfig(t *testing.T) {
	h, mux, _, f, cleanup := setupCC(t)
	defer cleanup()
	member := memberCookie(t, h, testMemberOne, "成员一")
	f.replies = []string{
		toolCallReply("c1", "propose_change", map[string]any{"item_id": "me.dev", "action": "update",
			"patch": map[string]any{"server": map[string]any{"host": "10.1.2.3", "port": 2222, "username": "dev"}}, "secret_fields": []string{"server.password"}, "summary": "设置开发机"}),
		textReply("请在卡片里填写 SSH 密码后确认。"),
	}
	w := do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"我的开发机是 10.1.2.3:2222，账号 dev"}]}`, member)
	props, _ := getPath(t, w, "data", "proposals").([]any)
	if len(props) != 1 {
		t.Fatalf("应有提议: %s", w.Body.String())
	}
	p := props[0].(map[string]any)
	if p["risk"] != nil && p["risk"] != "" {
		t.Fatal("个人配置不是高风险")
	}
	w = do(mux, http.MethodPost, "/api/config-center/proposals/"+p["id"].(string)+"/apply", `{"secrets":{"server.password":"pw-123"}}`, member)
	if getPath(t, w, "code") != float64(0) {
		t.Fatalf("确认失败: %s", w.Body.String())
	}
	prof := h.svc.GetDevProfile(testMemberOne)
	if prof.Server.Host != "10.1.2.3" || prof.Server.Port != 2222 || prof.Server.Password != "pw-123" {
		t.Fatalf("个人配置未写入: %+v", prof.Server)
	}

	// 成员让 AI 改系统配置：目录里没有，读取被拒，不会生成提议
	f.replies = []string{
		toolCallReply("c1", "propose_change", map[string]any{"item_id": "sys.ai", "action": "update", "patch": map[string]any{"model": "x"}, "summary": "越权"}),
		textReply("你没有权限修改 AI 模型。"),
	}
	w = do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"把模型改成 x"}]}`, member)
	if props, _ := getPath(t, w, "data", "proposals").([]any); len(props) != 0 {
		t.Fatalf("越权不应生成提议: %s", w.Body.String())
	}
	if !strings.Contains(f.bodies[len(f.bodies)-1], "没有权限") && !strings.Contains(f.bodies[len(f.bodies)-1], "读取") {
		t.Fatalf("工具结果应把失败原因告诉模型: %s", f.bodies[len(f.bodies)-1])
	}
}

func TestConfigCenter_AINotConfigured(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()
	admin := mockAdminCookie(t, mux)
	w := do(mux, http.MethodPost, "/api/config-center/chat", `{"messages":[{"role":"user","content":"hi"}]}`, admin)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "尚未配置") {
		t.Fatalf("未配置 AI 应提示: %d %s", w.Code, w.Body.String())
	}
}
