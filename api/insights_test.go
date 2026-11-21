package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestInsightGrantSeparation(t *testing.T) {
	p := &model.Project{ID: "p1", MemberIDs: []string{"ordinary", "granted"}, AdminIDs: []string{"project_admin"}, InsightMemberIDs: []string{"granted"}}
	cases := []struct {
		name string
		u    *model.WorkbenchUser
		want bool
	}{
		{"normal member", &model.WorkbenchUser{OpenID: "ordinary", Role: model.RoleMember}, false},
		{"granted member", &model.WorkbenchUser{OpenID: "granted", Role: model.RoleMember}, true},
		{"project admin", &model.WorkbenchUser{OpenID: "project_admin", Role: model.RoleMember}, true},
		{"system admin", &model.WorkbenchUser{OpenID: "global", Role: model.RoleAdmin}, true},
		{"non-member", &model.WorkbenchUser{OpenID: "unrelated", Role: model.RoleMember}, false},
	}
	for _, c := range cases {
		if got := insightAllowed(p, c.u); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if insightAllowed(nil, cases[0].u) {
		t.Fatal("nil project should not grant access")
	}
	if service.CanAccessProject(p, cases[4].u) {
		t.Fatal("project permission mismatch")
	}
}
func TestInsightEvidenceCannotBeInvented(t *testing.T) {
	src := map[string]model.InsightEvidence{
		"r:dev:record1": {ID: "r:dev:record1", Kind: "record", Title: "需求 A", ListID: "dev", RecordID: "record1"},
	}
	raw := `{"title":"风险分析","summary":"发现一个需要检查的问题","cards":[{"kind":"list","title":"风险","items":["可能延期"],"evidence_ids":["r:dev:record1","r:other:secret"]}]}`
	ans, err := insightParseAnswer(raw, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Evidence) != 1 || len(ans.Cards[0].EvidenceIDs) != 1 {
		t.Fatalf("unverified source survived: %+v", ans)
	}
	if ans.Evidence[0].RecordID != "record1" {
		t.Fatalf("wrong source: %+v", ans.Evidence[0])
	}
}

func TestInsightParseAnswer(t *testing.T) {
	const structured = `{"title":"风险分析","summary":"发现 {待跟进} 事项","cards":[{"kind":"list","title":"风险","items":["可能延期"]}]}`
	const fallback = "项目整体进展平稳，建议关注待办事项。"
	cases := []struct {
		name     string
		raw      string
		fallback bool
	}{
		{name: "plain JSON", raw: structured},
		{name: "fenced JSON", raw: "```json\n" + structured + "\n```"},
		{name: "JSON with surrounding prose", raw: "分析如下（参考 {草稿}）：\n" + structured + "\n以上为本轮分析。"},
		{name: "fenced JSON with surrounding prose", raw: "输出格式示例：{}。分析结果如下：\n```json\n" + structured + "\n```\n以上为本轮分析。"},
		{name: "fenced JSON followed by prose", raw: "~~~json\n" + structured + "\n~~~\n以上为本轮分析。"},
		{name: "non-JSON fallback", raw: fallback, fallback: true},
		{name: "malformed JSON fallback", raw: fallback + ` {"summary":`, fallback: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer, err := insightParseAnswer(tc.raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.fallback {
				if answer.Title != "AI 分析" || answer.Summary != tc.raw || answer.Cards == nil || len(answer.Cards) != 0 {
					t.Fatalf("unexpected fallback: %+v", answer)
				}
				return
			}
			if answer.Title != "风险分析" || answer.Summary != "发现 {待跟进} 事项" || len(answer.Cards) != 1 || answer.Cards[0].Kind != "list" {
				t.Fatalf("unexpected structured answer: %+v", answer)
			}
		})
	}
}

func TestInsightToolSearchLimitedToProvidedSnapshot(t *testing.T) {
	ds := service.InsightDataset{ProjectID: "p1", Lists: []service.InsightListSnapshot{
		{ID: "dev", Records: []service.InsightRecord{{EvidenceID: "r:dev:1", Title: "任务一", Fields: map[string]string{"状态": "进行中"}}}},
	}}
	result, ids := insightToolResult(nil, ds, true, "search_records", `{"query":"任务","list_id":"other","limit":1000}`)
	if len(ids) != 0 {
		t.Fatalf("cross-list records: %+v", result)
	}
	_, ids = insightToolResult(nil, ds, true, "search_records", `{"query":"任务","list_id":"dev"}`)
	if len(ids) != 1 || ids[0] != "r:dev:1" {
		t.Fatalf("search results: %+v", ids)
	}
}

func TestInsightDefaultLens(t *testing.T) {
	p := &model.Project{
		AdminIDs:  []string{"admin"},
		MemberIDs: []string{"exec", "pm", "dev", "qa", "member", "legacy", "forged"},
		MemberRoles: map[string]string{
			"admin": "executive", "exec": "executive", "pm": "pm", "dev": "dev", "qa": "qa",
			"member": "member", "forged": "admin", "outsider": "executive",
		},
	}
	cases := []struct{ id, systemRole, wantRole, wantLens string }{
		{"admin", model.RoleMember, "admin", "pm"},
		{"exec", model.RoleMember, "executive", "exec"},
		{"pm", model.RoleMember, "pm", "pm"},
		{"dev", model.RoleMember, "dev", "dev"},
		{"qa", model.RoleMember, "qa", "dev"},
		{"member", model.RoleMember, "member", "dev"},
		{"legacy", model.RoleMember, "member", "dev"},
		{"forged", model.RoleMember, "member", "dev"},
		{"outsider", model.RoleMember, "member", "dev"},
		{"outsider", model.RoleAdmin, "member", "pm"},
		{"exec", model.RoleAdmin, "executive", "pm"},
	}
	for _, tc := range cases {
		t.Run(tc.id+"/"+tc.systemRole, func(t *testing.T) {
			u := &model.WorkbenchUser{OpenID: tc.id, Role: tc.systemRole}
			if got := service.ProjectMemberRole(p, u.OpenID); got != tc.wantRole {
				t.Errorf("project role: got %q, want %q", got, tc.wantRole)
			}
			if got := service.InsightDefaultLens(p, u); got != tc.wantLens {
				t.Errorf("default lens: got %q, want %q", got, tc.wantLens)
			}
		})
	}
	if got := service.InsightDefaultLens(nil, nil); got != "dev" {
		t.Errorf("default lens without identity: %q", got)
	}
	if got := service.InsightDefaultLens(p, &model.WorkbenchUser{OpenID: "legacy", Role: model.RoleMember}); got != "dev" {
		t.Errorf("legacy member lens: %q", got)
	}
}

func TestInsightParseAnswerHealthAndActions(t *testing.T) {
	allowed := map[string]model.InsightEvidence{
		"l:dev":     {ID: "l:dev", Kind: "list"},
		"r:dev:one": {ID: "r:dev:one", Kind: "record"},
	}
	raw, err := json.Marshal(model.InsightAnswer{
		Summary:     "风险集中在联调",
		HealthScore: 118,
		HealthLevel: " WARN ",
		Headline:    "  " + strings.Repeat("进", 180),
		Actions: []model.InsightAction{
			{Title: " ", EvidenceIDs: []string{"l:dev"}},
			{
				Title: "  协调联调  ", Tag: strings.Repeat("急", 25), Tone: " RISK ",
				Desc: strings.Repeat("证", 350), Prompt: strings.Repeat("问", 350),
				EvidenceIDs: []string{"r:other:private", "r:dev:one", "r:dev:one"},
			},
			{Title: "检查接口", Tone: "invalid"},
			{Title: "确认复测"},
			{Title: "通知上游"},
			{Title: "超出上限", EvidenceIDs: []string{"l:dev"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := insightParseAnswer(string(raw), allowed)
	if err != nil {
		t.Fatal(err)
	}
	if a.HealthScore != 100 || a.HealthLevel != "warn" || a.Headline != strings.Repeat("进", 120) {
		t.Fatalf("unexpected health fields: %d %q %q", a.HealthScore, a.HealthLevel, a.Headline)
	}
	if len(a.Actions) != 4 || a.Actions[1].Tone != "info" || a.Actions[3].Title != "通知上游" {
		t.Fatalf("unexpected action selection: %+v", a.Actions)
	}
	first := a.Actions[0]
	if first.Title != "协调联调" || first.Tone != "risk" || len([]rune(first.Tag)) != 20 ||
		len([]rune(first.Desc)) != 300 || len([]rune(first.Prompt)) != 300 {
		t.Fatalf("unexpected action sanitization: %+v", first)
	}
	if !slices.Equal(first.EvidenceIDs, []string{"r:dev:one"}) || len(a.Evidence) != 1 || a.Evidence[0].ID != "r:dev:one" {
		t.Fatalf("action-only evidence must be verified and returned: %+v / %+v", first.EvidenceIDs, a.Evidence)
	}

	a, err = insightParseAnswer(`{"summary":"证据不足","health_score":-23,"health_level":"unknown","headline":" "}`, nil)
	if err != nil || a.HealthScore != 0 || a.HealthLevel != "" || a.Headline != "" || len(a.Actions) != 0 {
		t.Fatalf("unexpected optional fields: %+v / %v", a, err)
	}
}

func TestInsightDashboardEnrichedViewerMetrics(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.AppConfig{}
	cfg.Server.DataDir, cfg.Server.Mock = dir, true
	svc := service.NewWorkbenchService(cfg, store)
	viewer, err := svc.UpsertWorkbenchUser(testMemberOne, "Alice", model.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	p := svc.GetProject("default")
	p.MemberIDs = []string{viewer.OpenID}
	p.MemberRoles = map[string]string{viewer.OpenID: "executive"}
	p.InsightMemberIDs = []string{viewer.OpenID}
	if err := svc.SaveProject(service.ActorFromUser(viewer), p); err != nil {
		t.Fatal(err)
	}

	list, err := store.CreateListDef(model.ListDef{Name: "交付清单", AssigneeField: "牵头", AppToken: "base_metrics", TableID: "tbl_metrics"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "负责人邮箱"}, {Name: "优先级密码"}, {Name: "更新时间密钥", Type: 1002},
		{Name: "负责人"}, {Name: "牵头"}, {Name: "priority"}, {Name: "状态"}, {Name: "截止日期"},
		{Name: "最后变更", Type: 1002},
	}
	records := []model.ListRecord{
		{RecordID: "rec1", Fields: map[string]string{
			"牵头": "Alice、Bob, Alice", "负责人": "Fallback", "负责人邮箱": "private@example.invalid",
			"priority": "P1", "优先级密码": "secret", "状态": "进行中", "最后变更": "2020-01-01T00:00:00+08:00",
			"截止日期": "2020-01-02",
		}},
		{RecordID: "rec2", Fields: map[string]string{"牵头": " alice ", "priority": "P1", "状态": "已完成", "最后变更": "2020-01-01"}},
		{RecordID: "rec3", Fields: map[string]string{"牵头": "Alicia", "priority": "P2", "状态": "未开始", "最后变更": "无效日期", "更新时间密钥": "2020-01-01"}},
		{RecordID: "rec4", Fields: map[string]string{"牵头": "Bob", "状态": "进行中", "最后变更": time.Now().Format(time.RFC3339)}},
	}
	if err := store.SaveListData(list.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(cfg, svc)

	accessReq := httptest.NewRequest(http.MethodGet, "/api/insights/access", nil)
	access := httptest.NewRecorder()
	h.handleInsightAccess(access, accessReq.WithContext(withUser(accessReq.Context(), viewer)))
	if access.Code != http.StatusOK || getPath(t, access, "data", "default_lens") != "exec" || getPath(t, access, "data", "project_role") != "executive" {
		t.Fatalf("bad access metadata: %d %s", access.Code, access.Body)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/insights/dashboard", nil)
	w := httptest.NewRecorder()
	h.handleInsightDashboard(w, req.WithContext(withUser(req.Context(), viewer)))
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard: %d %s", w.Code, w.Body)
	}
	var res struct {
		Data struct {
			DefaultLens string `json:"default_lens"`
			ProjectRole string `json:"project_role"`
			ViewerName  string `json:"viewer_name"`
			Lists       []struct {
				ID         string         `json:"id"`
				Total      int            `json:"total"`
				Completed  int            `json:"completed"`
				Overdue    int            `json:"overdue"`
				Rate       float64        `json:"completion_rate_pct"`
				Assignees  map[string]int `json:"assignee_counts"`
				Priorities map[string]int `json:"priority_counts"`
				Stale      int            `json:"stale_count"`
				MyOpen     int            `json:"my_open_count"`
				MyTotal    int            `json:"my_total_count"`
			} `json:"lists"`
		} `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&res); err != nil {
		t.Fatal(err)
	}
	if res.Data.DefaultLens != "exec" || res.Data.ProjectRole != "executive" || res.Data.ViewerName != "Alice" {
		t.Fatalf("unexpected dashboard metadata: %+v", res.Data)
	}
	for _, got := range res.Data.Lists {
		if got.ID != list.ID {
			continue
		}
		if got.Total != 4 || got.Completed != 1 || got.Overdue != 1 || got.Rate != 25 ||
			got.Stale != 1 || got.MyOpen != 1 || got.MyTotal != 2 ||
			!maps.Equal(got.Assignees, map[string]int{"Alice": 1, "Bob": 2, "Alicia": 1}) ||
			!maps.Equal(got.Priorities, map[string]int{"P1": 2, "P2": 1}) {
			t.Fatalf("unexpected dashboard aggregates: %+v", got)
		}
		return
	}
	t.Fatalf("dashboard did not include the requested test list: %+v", res.Data.Lists)
}
