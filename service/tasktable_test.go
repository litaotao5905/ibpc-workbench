package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// ---------- 纯逻辑：双向合并判定 ----------

func TestPlanTaskRows(t *testing.T) {
	known := map[string]bool{"r1": true, "r2": true, "r3": true}
	rows := []feishu.TaskTableRow{
		{RecordID: "row_a", ConvID: "a", Title: "A", Links: []string{"r1"}},
		{RecordID: "row_b", ConvID: "b", Title: "B", Links: []string{"r2", "r_gone"}},
		{RecordID: "row_c", ConvID: "c", Title: "C", Links: []string{"r1"}},
		{RecordID: "row_x", ConvID: "x_unknown", Title: "X", Links: []string{"r1"}},
		{RecordID: "row_e", ConvID: "e", Title: "E", Links: []string{"r1"}},
	}
	convs := []taskRowConv{
		// a：表格与快照一致，本地无修改 → 无动作
		{ConvID: "a", Title: "A", Links: []string{"r1"}, RowID: "row_a", Snapshot: []string{"r1"}, Synced: true},
		// b：表格改成 r2（+已删除的开发项）≠ 快照 r1，本地无修改 → 采纳 r2，不回写
		{ConvID: "b", Title: "B", Links: []string{"r1"}, RowID: "row_b", Snapshot: []string{"r1"}, Synced: true},
		// c：本地有未推送修改 → 工作台覆盖表格
		{ConvID: "c", Title: "C", Links: []string{"r2", "r3"}, RowID: "row_c", Snapshot: []string{"r1"}, Synced: true, Dirty: true, Rev: 3},
		// d：已绑定但表格没有行 → 新建
		{ConvID: "d", Title: "D", Creator: "李涛涛", Links: []string{"r3", "r_gone"}},
		// e：全部解绑（未推送）→ 保留行、清空关联
		{ConvID: "e", Title: "E", Links: nil, RowID: "row_e", Snapshot: []string{"r1"}, Synced: true, Dirty: true},
		// f：未绑定也没有行 → 不建行
		{ConvID: "f", Title: "F"},
	}
	acts := planTaskRows(convs, rows, known)
	got := map[string]taskRowAction{}
	for _, a := range acts {
		got[a.ConvID] = a
	}
	if _, ok := got["a"]; ok {
		t.Errorf("a 不应有动作: %+v", got["a"])
	}
	if _, ok := got["f"]; ok {
		t.Errorf("f 不应建行: %+v", got["f"])
	}
	if b := got["b"]; !b.Adopt || !slices.Equal(b.AdoptLinks, []string{"r2"}) || b.Update || !slices.Equal(b.Snapshot, []string{"r2"}) {
		t.Errorf("b 应采纳表格 r2（忽略已删除项）且不回写: %+v", b)
	}
	if c := got["c"]; c.Adopt || !c.Update || !slices.Equal(c.Write.Links, []string{"r2", "r3"}) || c.Write.RecordID != "row_c" || c.Rev != 3 {
		t.Errorf("c 应以工作台覆盖表格: %+v", c)
	}
	if d := got["d"]; !d.Create || !slices.Equal(d.Write.Links, []string{"r3"}) || d.Write.ConvID != "d" || d.Write.Creator != "李涛涛" || d.Write.Title != "D" {
		t.Errorf("d 应新建行: %+v", d)
	}
	if e := got["e"]; !e.Update || len(e.Write.Links) != 0 || e.Write.RecordID != "row_e" || e.ClearRow {
		t.Errorf("e 应保留行并清空关联: %+v", e)
	}
	if len(acts) != 4 {
		t.Errorf("动作数 = %d: %+v", len(acts), acts)
	}
}

func TestPlanTaskRows_FirstContactAndTitle(t *testing.T) {
	known := map[string]bool{"r1": true, "r2": true}
	rows := []feishu.TaskTableRow{
		{RecordID: "row_1", ConvID: "p", Links: []string{"r2"}, Title: "旧标题"},
		{RecordID: "row_dup", ConvID: "p", Links: []string{"r1"}},
		{RecordID: "row_q", ConvID: "q", Links: []string{"r1", "r2"}, Title: "Q"},
		{RecordID: "row_t", ConvID: "t", Links: []string{"r1"}, Title: "旧", Creator: "张三"},
	}
	convs := []taskRowConv{
		// p：从未对上过、本地已有绑定 → 工作台为准（同一会话多行只看第一行）
		{ConvID: "p", Title: "新标题", Links: []string{"r1"}},
		// q：从未对上过、本地没有绑定、表格里有人填了关联 → 采纳表格
		{ConvID: "q", Title: "Q"},
		// t：关联一致，只是会话标题变了 → 更新标题；发起人本地为空时不覆盖表格
		{ConvID: "t", Title: "新", Links: []string{"r1"}, RowID: "row_t", Snapshot: []string{"r1"}, Synced: true},
	}
	got := map[string]taskRowAction{}
	for _, a := range planTaskRows(convs, rows, known) {
		got[a.ConvID] = a
	}
	if p := got["p"]; p.Adopt || !p.Update || p.Write.RecordID != "row_1" || !slices.Equal(p.Write.Links, []string{"r1"}) || p.RowID != "row_1" {
		t.Errorf("p: %+v", p)
	}
	if q := got["q"]; !q.Adopt || !slices.Equal(q.AdoptLinks, []string{"r1", "r2"}) || q.Update {
		t.Errorf("q: %+v", q)
	}
	if tt := got["t"]; !tt.Update || tt.Write.Title != "新" || tt.Adopt || tt.Write.Creator != "" {
		t.Errorf("t: %+v", tt)
	}
}

// ---------- 与飞书交互：模拟「开发任务」表 ----------

type fakeTaskTable struct {
	mu         sync.Mutex
	t          *testing.T
	exists     bool
	rows       map[string]map[string]any // record_id → fields
	order      []string
	nextID     int
	failUpdate bool
	creates    int
	updates    int
	lists      int
}

func (f *fakeTaskTable) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{"code": 0, "tenant_access_token": "t-tenant", "expire": 7200})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/bascnREAL/tables", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		items := []any{map[string]any{"table_id": "tblDev", "name": "开发清单"}}
		if f.exists {
			items = append(items, map[string]any{"table_id": "tblTask", "name": "开发任务"})
		}
		writeTestJSON(w, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/bascnREAL/tables/tblTask/fields", func(w http.ResponseWriter, r *http.Request) {
		var items []any
		for _, n := range []string{"任务名称", "关联开发项", "话题链接", "发起人", "会话ID"} {
			items = append(items, map[string]any{"field_name": n, "field_id": "fld" + n})
		}
		writeTestJSON(w, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/bascnREAL/tables/tblTask/records", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lists++
		var items []any
		for _, id := range f.order {
			items = append(items, map[string]any{"record_id": id, "fields": f.rows[id]})
		}
		writeTestJSON(w, map[string]any{"code": 0, "data": map[string]any{"items": items, "has_more": false}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/bascnREAL/tables/tblTask/records/batch_create", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.creates++
		var body struct {
			Records []struct {
				Fields map[string]any `json:"fields"`
			} `json:"records"`
		}
		decodeTestBody(f.t, r, &body)
		var out []any
		for _, rec := range body.Records {
			f.nextID++
			id := fmt.Sprintf("row%d", f.nextID)
			f.rows[id] = toReadFormat(rec.Fields)
			f.order = append(f.order, id)
			out = append(out, map[string]any{"record_id": id})
		}
		writeTestJSON(w, map[string]any{"code": 0, "data": map[string]any{"records": out}})
	})
	mux.HandleFunc("/open-apis/bitable/v1/apps/bascnREAL/tables/tblTask/records/batch_update", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.updates++
		if f.failUpdate {
			writeTestJSON(w, map[string]any{"code": 1254291, "msg": "write conflict"})
			return
		}
		var body struct {
			Records []struct {
				RecordID string         `json:"record_id"`
				Fields   map[string]any `json:"fields"`
			} `json:"records"`
		}
		decodeTestBody(f.t, r, &body)
		for _, rec := range body.Records {
			if _, ok := rec.Fields["关联开发项"]; !ok {
				f.t.Errorf("更新应总带上关联开发项: %v", rec.Fields)
			}
			cur := f.rows[rec.RecordID]
			for k, v := range toReadFormat(rec.Fields) {
				cur[k] = v
			}
		}
		writeTestJSON(w, map[string]any{"code": 0, "data": map[string]any{}})
	})
	return mux
}

// toReadFormat 把写入格式转成列表接口的读出格式（关联 → {"link_record_ids":[...]}，文本 → 富文本段）
func toReadFormat(fields map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range fields {
		switch k {
		case "关联开发项":
			ids := []any{}
			if arr, ok := v.([]any); ok {
				ids = arr
			}
			out[k] = map[string]any{"link_record_ids": ids}
		default:
			out[k] = []any{map[string]any{"text": v, "type": "text"}}
		}
	}
	return out
}

func (f *fakeTaskTable) linksOf(convID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range f.order {
		row := f.rows[id]
		if feishuText(row["会话ID"]) == convID {
			var out []string
			if m, ok := row["关联开发项"].(map[string]any); ok {
				if arr, ok := m["link_record_ids"].([]any); ok {
					for _, x := range arr {
						out = append(out, x.(string))
					}
				}
			}
			return out
		}
	}
	return nil
}

func (f *fakeTaskTable) setLinks(convID string, links ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range f.order {
		if feishuText(f.rows[id]["会话ID"]) == convID {
			arr := []any{}
			for _, l := range links {
				arr = append(arr, l)
			}
			f.rows[id]["关联开发项"] = map[string]any{"link_record_ids": arr}
		}
	}
}

func feishuText(v any) string {
	arr, _ := v.([]any)
	var sb strings.Builder
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			sb.WriteString(fmt.Sprint(m["text"]))
		}
	}
	return sb.String()
}

func writeTestJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func decodeTestBody(t *testing.T, r *http.Request, v any) {
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, v); err != nil {
		t.Errorf("解析请求体失败: %v (%s)", err, b)
	}
}

func newTaskTableService(t *testing.T, exists bool) (*WorkbenchService, *fakeTaskTable) {
	t.Helper()
	svc, _, cfg := newMockServiceWithCfg(t)
	f := &fakeTaskTable{t: t, exists: exists, rows: map[string]map[string]any{}}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	cfg.Feishu.AppSecret = "test_secret"
	cfg.Bitable.AppToken = "bascnREAL"
	cfg.Bitable.TableID = "tblDev"
	return svc, f
}

func TestSyncTaskTable_TwoWay(t *testing.T) {
	svc, f := newTaskTableService(t, true)

	// 1. 存量会话（种子里两个会话都只绑了 task_001）上线时自动补建行，一次批量请求
	svc.syncTaskTable()
	if f.creates != 1 || len(f.order) != 2 {
		t.Fatalf("应一次批量新建 2 行: creates=%d rows=%d", f.creates, len(f.order))
	}
	if got := f.linksOf("conv_001_1"); !slices.Equal(got, []string{"rec_demo_001"}) {
		t.Fatalf("conv_001_1 行关联 = %v", got)
	}
	c1 := svc.GetConversation("conv_001_1")
	if c1.TaskRowID == "" || c1.TaskRowDirty || !c1.TaskRowSynced {
		t.Fatalf("建行后应记录行号并清除未推送: %+v", c1)
	}

	// 2. 工作台改绑定 → 立即推送
	if _, err := svc.BindConversationTasks("conv_001_1", []string{"task_001", "iBPC-DEV-2026-002", "task_003", "task_001"}); err != nil {
		t.Fatal(err)
	}
	if got := f.linksOf("conv_001_1"); !slices.Equal(got, []string{"rec_demo_001", "rec_demo_002", "rec_demo_003"}) {
		t.Fatalf("改绑定后表格关联 = %v", got)
	}
	if c := svc.GetConversation("conv_001_1"); c.TaskRowDirty || len(c.TaskIDs) != 3 {
		t.Fatalf("推送成功后应清除未推送标记: %+v", c)
	}

	// 3. 表格里改了关联（含本地不存在的开发项）→ 全量同步时采纳
	f.setLinks("conv_001_2", "rec_demo_003", "rec_unknown")
	updatesBefore := f.updates
	svc.syncTaskTable()
	c2 := svc.GetConversation("conv_001_2")
	if !slices.Equal(c2.TaskIDs, []string{"task_003"}) || c2.TaskID != "task_003" || !c2.BindingManual || c2.TaskRowDirty {
		t.Fatalf("应采纳表格的关联: %+v", c2)
	}
	if f.updates != updatesBefore {
		t.Fatalf("单纯采纳不应回写表格: updates %d → %d", updatesBefore, f.updates)
	}

	// 4. 冲突：表格改了，同时工作台也改了但推送失败 → 下次同步工作台覆盖表格
	f.setLinks("conv_001_1", "rec_demo_004")
	f.failUpdate = true
	if _, err := svc.BindConversationTasks("conv_001_1", []string{"task_002"}); err != nil {
		t.Fatalf("推送失败不应让绑定失败: %v", err)
	}
	if c := svc.GetConversation("conv_001_1"); !c.TaskRowDirty || !slices.Equal(c.TaskIDs, []string{"task_002"}) {
		t.Fatalf("推送失败应保留未推送标记: %+v", c)
	}
	f.failUpdate = false
	svc.syncTaskTable()
	if got := f.linksOf("conv_001_1"); !slices.Equal(got, []string{"rec_demo_002"}) {
		t.Fatalf("冲突时应以工作台为准，表格关联 = %v", got)
	}
	if c := svc.GetConversation("conv_001_1"); c.TaskRowDirty || !slices.Equal(c.TaskIDs, []string{"task_002"}) {
		t.Fatalf("冲突后本地应保持工作台的值: %+v", c)
	}

	// 5. 清空绑定：保留行，关联清空；归入通用会话
	if _, err := svc.BindConversationTasks("conv_001_1", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.linksOf("conv_001_1"); len(got) != 0 || len(f.order) != 2 {
		t.Fatalf("清空后应保留行且关联为空: links=%v rows=%d", got, len(f.order))
	}
	if !hasConv(svc.store.GetGeneralConversations(), "conv_001_1") {
		t.Fatal("清空后应归入通用会话")
	}

	// 6. 稳定状态下再同步一次：不写表格
	creates, updates := f.creates, f.updates
	svc.syncTaskTable()
	if f.creates != creates || f.updates != updates {
		t.Fatalf("无变化时不应写表格: creates %d→%d updates %d→%d", creates, f.creates, updates, f.updates)
	}
}

func TestSyncTaskTable_TableMissingDisablesQuietly(t *testing.T) {
	svc, f := newTaskTableService(t, false)
	if _, err := svc.BindConversationTasks("conv_001_1", []string{"task_002"}); err != nil {
		t.Fatalf("没有「开发任务」表时绑定仍应成功: %v", err)
	}
	svc.syncTaskTable()
	if f.creates+f.updates+f.lists != 0 {
		t.Fatalf("表不存在时不应读写记录: %+v", f)
	}
	if c := svc.GetConversation("conv_001_1"); !c.TaskRowDirty || !slices.Equal(c.TaskIDs, []string{"task_002"}) {
		t.Fatalf("本地绑定照常生效并保留未推送: %+v", c)
	}
}

// mock 模式：多选绑定照常可用，不访问飞书
func TestBindConversationTasks_MockMultiAndAutoAppend(t *testing.T) {
	svc, store := newMockService(t)
	conv, err := svc.BindConversationTasks("conv_001_1", []string{"task_002", "task_003", "task_004"})
	if err != nil {
		t.Fatal(err)
	}
	if conv.TaskID != "task_002" || !slices.Equal(conv.TaskIDs, []string{"task_002", "task_003", "task_004"}) || len(conv.TaskCodes) != 3 {
		t.Fatalf("绑定 3 项: %+v", conv)
	}
	for _, id := range []string{"task_002", "task_003", "task_004"} {
		if !hasConv(svc.GetTaskConversations(id), conv.ID) {
			t.Fatalf("%s 的关联话题应包含该会话", id)
		}
	}
	if hasConv(svc.GetTaskConversations("task_001"), conv.ID) {
		t.Fatal("task_001 不应再包含该会话")
	}
	if _, err := svc.BindConversationTasks(conv.ID, []string{"task_002", "task_missing"}); err == nil {
		t.Fatal("有不存在的开发项时应报错")
	}
	if c := store.GetConversationByID(conv.ID); len(c.TaskIDs) != 3 {
		t.Fatalf("校验失败时不应修改绑定: %+v", c)
	}

	// 自动绑定：未手动改过的会话，话题里识别到的编号追加进列表，不删除已有
	svc.fetchGroupTopics = func(chatID string) ([]*feishu.FeishuTopic, error) {
		return []*feishu.FeishuTopic{
			{MessageID: "om_seed_root_002", Title: "iBPC-DEV-2026-003 与 iBPC-DEV-2026-002 联调"},
			{MessageID: "om_new_two", Title: "iBPC-DEV-2026-004 和 iBPC-DEV-2026-001"},
		}, nil
	}
	if err := svc.syncGroupTopicsOnce(); err != nil {
		t.Fatal(err)
	}
	c2 := store.GetConversationByID("conv_001_2")
	if !slices.Equal(c2.TaskIDs, []string{"task_001", "task_003", "task_002"}) || c2.TaskID != "task_001" || c2.BindingManual || !c2.TaskRowDirty {
		t.Fatalf("应追加识别到的编号: %+v", c2)
	}
	nc := store.GetConversationByRootID("om_new_two")
	if nc == nil || !slices.Equal(nc.TaskIDs, []string{"task_004", "task_001"}) {
		t.Fatalf("新话题应按出现顺序绑定全部编号: %+v", nc)
	}
	// 手动改过的会话不追加
	if c := store.GetConversationByID("conv_001_1"); !slices.Equal(c.TaskIDs, []string{"task_002", "task_003", "task_004"}) {
		t.Fatalf("手动绑定不应被同步改写: %+v", c)
	}
	_ = model.StatusDone
}
