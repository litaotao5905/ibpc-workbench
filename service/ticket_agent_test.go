package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
	"ibpc-workbench/storage"
)

func ticketFixture(t *testing.T) (*WorkbenchService, *storage.Store, *model.WorkbenchUser, string) {
	t.Helper()
	svc, store := newMockService(t)
	user := store.UserByOpenID(model.SeedAdminOpenID)
	def, err := store.CreateListDef(model.ListDef{Name: "问题登记", AppToken: "app_ticket", TableID: "tbl_ticket", Editable: true, TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "标题", Type: 1, Primary: true},
		{Name: "产品", Type: 3, Options: []string{"HR2.0", "HR 门户"}},
		{Name: "环境", Type: 3, Options: []string{"生产", "测试"}},
		{Name: "负责人", Type: 11},
		{Name: "金额", Type: 2},
		{Name: "仅系统可编辑", Type: 1, ReadOnly: true},
	}
	rows := []model.ListRecord{
		{RecordID: "rec_visible", Fields: map[string]string{"标题": "门户登录异常", "负责人": "张三", "仅系统可编辑": "private"}, UserIDs: map[string][]string{"负责人": {"ou_ticket_first"}}},
		{RecordID: "rec_second", Fields: map[string]string{"负责人": "张三"}, UserIDs: map[string][]string{"负责人": {"ou_ticket_second"}}},
	}
	if err := store.SaveListData(def.ID, fields, rows, time.Now()); err != nil {
		t.Fatal(err)
	}
	return svc, store, user, def.ID
}

func ticketModel(t *testing.T, result string, inspect func(PiAgentRequest)) func(context.Context, PiAgentRequest) (piagent.RunResult, error) {
	t.Helper()
	return func(_ context.Context, req PiAgentRequest) (piagent.RunResult, error) {
		if req.SystemPrompt == ticketIntentPrompt {
			if len(req.Tools) != 0 {
				t.Error("intent check exposed tools")
			}
			return piagent.RunResult{Text: `{"intent":"ticket"}`}, nil
		}
		if inspect != nil {
			inspect(req)
		}
		return piagent.RunResult{Text: result}, nil
	}
}

func TestTicketAgentMultiTurnAndResume(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	first, err := svc.runTicketTurn(context.Background(), user, list, TicketAgentRequest{Message: "HR2.0、登录异常"}, nil,
		ticketModel(t, `{"in_scope":true,"reply":"在哪个环境？","field_changes":{"标题":"登录异常","产品":"HR2.0"},"questions":[{"field":"环境","message":"生产还是测试？"}]}`, nil), svc.ticketScope)
	if err != nil || first.DraftID == "" || first.DraftRevision != 2 || len(first.Questions) != 1 || first.ReadyToSubmit {
		t.Fatalf("first = %+v, %v", first, err)
	}
	next := TicketAgentRequest{DraftID: first.DraftID, DraftRevision: first.DraftRevision, Message: "不是 HR2.0，是 HR 门户"}
	second, err := svc.runTicketTurn(context.Background(), user, list, next, nil,
		ticketModel(t, `{"in_scope":true,"reply":"产品已更正","field_changes":{"产品":"HR 门户","标题":"不相关变更"}}`, func(req PiAgentRequest) {
			if len(req.Messages) != 3 || req.Messages[0].Content != "HR2.0、登录异常" || !strings.Contains(req.Messages[2].Content, "登录异常") {
				t.Errorf("second turn lost server context: %#v", req.Messages)
			}
		}), svc.ticketScope)
	if err != nil || len(second.FieldChanges) != 1 || second.FieldChanges["产品"] != "HR 门户" ||
		second.Fields["标题"].Value != "登录异常" || len(second.Questions) != 1 || second.ReadyToSubmit || second.DraftRevision <= first.DraftRevision {
		t.Fatalf("second = %+v, %v", second, err)
	}
	next = TicketAgentRequest{DraftID: first.DraftID, DraftRevision: second.DraftRevision, CurrentFields: map[string]string{"环境": "生产"}}
	third, err := svc.RunTicketTurn(context.Background(), user, list, next, nil)
	if err != nil || !third.ReadyToSubmit || !third.Fields["环境"].Confirmed || len(third.Questions) != 0 || len(third.FieldChanges) != 0 {
		t.Fatalf("third = %+v, %v", third, err)
	}

	// Re-open the service using its persisted directory.
	st, err := storage.NewStore(svc.cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := NewWorkbenchService(svc.cfg, st)
	resumed, err := restarted.GetTicketDraft(user, list, first.DraftID)
	if err != nil || !resumed.ReadyToSubmit || resumed.DraftRevision != third.DraftRevision ||
		resumed.Fields["产品"].Value != "HR 门户" || resumed.Fields["环境"].Source != "user" || len(resumed.Evidence) != 0 {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
}

func TestTicketAgentManualEditWinsWhilePiRuns(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	base, err := svc.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{CurrentFields: map[string]string{"标题": "初始"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	type outcome struct {
		res TicketAgentResponse
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		req := TicketAgentRequest{DraftID: base.DraftID, DraftRevision: base.DraftRevision, Message: "填充产品和金额"}
		res, err := svc.runTicketTurn(context.Background(), user, list, req, nil,
			ticketModel(t, `{"in_scope":true,"field_changes":{"产品":"HR2.0","金额":"100"}}`, func(PiAgentRequest) {
				close(entered)
				<-release
			}), svc.ticketScope)
		done <- outcome{res, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model turn did not start")
	}
	manual := TicketAgentRequest{DraftID: base.DraftID, DraftRevision: base.DraftRevision, CurrentFields: map[string]string{"产品": ""}}
	userEdit, err := svc.RunTicketTurn(context.Background(), user, list, manual, nil)
	if err != nil || !userEdit.Fields["产品"].Confirmed || userEdit.Fields["产品"].Value != "" {
		t.Fatalf("manual clear = %+v, %v", userEdit, err)
	}
	manual.CurrentFields["产品"] = "HR2.0"
	if _, err := svc.RunTicketTurn(context.Background(), user, list, manual, nil); !errors.Is(err, ErrTicketDraftConflict) {
		t.Fatalf("older human edit should conflict: %v", err)
	}
	release <- struct{}{}
	got := <-done
	if !errors.Is(got.err, ErrTicketDraftConflict) || got.res.DraftRevision != userEdit.DraftRevision ||
		len(got.res.FieldChanges) != 0 || len(got.res.Evidence) != 0 || got.res.Fields["产品"].Source != "user" {
		t.Fatalf("late model reply = %+v, %v", got.res, got.err)
	}

	later := TicketAgentRequest{DraftID: base.DraftID, DraftRevision: userEdit.DraftRevision, Message: "加上金额"}
	res, err := svc.runTicketTurn(context.Background(), user, list, later, nil, ticketModel(t,
		`{"in_scope":true,"field_changes":{"产品":"HR2.0","金额":"100"}}`, nil), svc.ticketScope)
	if err != nil || len(res.FieldChanges) != 1 || res.FieldChanges["金额"] != "100" || res.Fields["产品"].Value != "" {
		t.Fatalf("later model reply = %+v, %v", res, err)
	}
}

func TestTicketAgentWhitelistedToolsAndValidation(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	var called bool
	res, err := svc.runTicketTurn(context.Background(), user, list, TicketAgentRequest{Message: "选择张三"}, nil,
		ticketModel(t, `{"in_scope":true,"field_changes":{"环境":"未知环境","金额":"Infinity","负责人":[{"id":"ou_ticket_first"}],"仅系统可编辑":"private","别的清单":"secret"}}`, func(req PiAgentRequest) {
			called = true
			var names []string
			for _, tool := range req.Tools {
				names = append(names, tool.Name)
				var args json.RawMessage
				switch tool.Name {
				case "search_people":
					args = json.RawMessage(`{"query":"张三"}`)
				case "validate_fields_draft":
					args = json.RawMessage(`{"fields":{"负责人":"张三","环境":"未知环境"}}`)
				default:
					args = json.RawMessage(`{}`)
				}
				body, err := tool.Handler(context.Background(), args)
				if err != nil || strings.Contains(body, "private") || strings.Contains(body, "仅系统可编辑") {
					t.Errorf("tool %s = %q, %v", tool.Name, body, err)
				}
				if tool.Name == "search_people" && (!strings.Contains(body, "ou_ticket_first") || !strings.Contains(body, "ou_ticket_second")) {
					t.Errorf("same-name people should both be returned: %s", body)
				}
				if tool.Name == "validate_fields_draft" && (!strings.Contains(body, "多个同名") || !strings.Contains(body, `"valid":false`)) {
					t.Errorf("validation did not reject bad options: %s", body)
				}
			}
			if !slices.Equal(names, []string{"read_list_fields", "search_sample_records", "search_people", "validate_fields_draft"}) {
				t.Errorf("unexpected tools: %v", names)
			}
		}), svc.ticketScope)
	if err != nil || !called || len(res.FieldChanges) != 0 || res.ReadyToSubmit ||
		!ticketHasWarning(res, "invalid_suggestion") || len(res.Questions) < 3 {
		t.Fatalf("validation = %+v, %v", res, err)
	}
	_, err = svc.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{CurrentFields: map[string]string{"仅系统可编辑": "尝试写入"}}, nil)
	if !errors.Is(err, ErrTicketAccess) {
		t.Fatalf("read-only field accepted: %v", err)
	}
}

func TestTicketAgentOffTopicAndTimeout(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	svc.SetTicketAuthorizedSearch(func(context.Context, TicketSearchRequest) (TicketSearchResult, error) {
		t.Error("off-topic or failed turns must not search history")
		return TicketSearchResult{}, nil
	})
	for _, message := range []string{"北京今天的天气？", "帮我写一个 Go 程序"} {
		runs := 0
		res, err := svc.runTicketTurn(context.Background(), user, list, TicketAgentRequest{Message: message}, nil,
			func(_ context.Context, req PiAgentRequest) (piagent.RunResult, error) {
				runs++
				if req.SystemPrompt != ticketIntentPrompt || len(req.Tools) != 0 {
					t.Error("off-topic prompt reached the tool-enabled model")
				}
				return piagent.RunResult{Text: `{"intent":"other"}`}, nil
			}, svc.ticketScope)
		if err != nil || runs != 1 || res.Reply != ticketScopeReply || len(res.FieldChanges)+len(res.Evidence) != 0 {
			t.Fatalf("off-topic = %+v, %v", res, err)
		}
	}
	res, err := svc.runTicketTurn(context.Background(), user, list,
		TicketAgentRequest{Message: "登录异常", CurrentFields: map[string]string{"标题": "已手填"}},
		nil, func(context.Context, PiAgentRequest) (piagent.RunResult, error) {
			return piagent.RunResult{}, context.DeadlineExceeded
		}, svc.ticketScope)
	if err != nil || !ticketHasWarning(res, "agent_timeout") || res.DraftRevision != 1 || res.ReadyToSubmit {
		t.Fatalf("timeout = %+v, %v", res, err)
	}
	saved, err := svc.GetTicketDraft(user, list, res.DraftID)
	if err != nil || saved.Fields["标题"].Value != "已手填" {
		t.Fatalf("timeout lost manual data: %+v, %v", saved, err)
	}
}

func TestTicketAgentAuthorizedEvidenceAndRevocation(t *testing.T) {
	svc, store, user, list := ticketFixture(t)
	run := ticketModel(t, `{"in_scope":true,"field_changes":{"标题":"门户登录失败"}}`, nil)
	req := TicketAgentRequest{Message: "门户登录失败"}
	without, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || len(without.Evidence) != 0 || !ticketHasWarning(without, "similar_search_unavailable") {
		t.Fatalf("unwired knowledge = %+v, %v", without, err)
	}
	good := TicketSearchHit{ProjectID: "default", OpenID: user.OpenID, SourceID: list, RecordID: "rec_visible", URL: "https://tenant.feishu.cn/base/demo?record=rec_visible"}
	svc.SetTicketAuthorizedSearch(func(_ context.Context, q TicketSearchRequest) (TicketSearchResult, error) {
		if q.ProjectID != "default" || q.OpenID != user.OpenID || q.ListID != list || q.Feature != "issue-assist" || q.Text != req.Message || q.Limit != 5 {
			t.Errorf("authority context not forwarded: %+v", q)
		}
		wrongProject, wrongUser, wrongList, hiddenRow, wrongURL := good, good, good, good, good
		wrongProject.ProjectID, wrongUser.OpenID, wrongList.SourceID = "other", "ou_other", "another_list"
		hiddenRow.RecordID, wrongURL.URL = "rec_hidden", "https://not-feishu.cn/base/stolen"
		return TicketSearchResult{Hits: []TicketSearchHit{wrongProject, wrongUser, wrongList, hiddenRow, wrongURL, good, good}, Partial: true}, nil
	})
	got, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || len(got.Evidence) != 1 || !got.Evidence[0].Uncertain || got.Evidence[0].Title != "门户登录异常" ||
		!strings.Contains(got.Evidence[0].Reason, "门户登录") || !ticketHasWarning(got, "similar_search_partial") {
		t.Fatalf("authorized search = %+v, %v", got, err)
	}
	svc.SetTicketAuthorizedSearch(func(context.Context, TicketSearchRequest) (TicketSearchResult, error) {
		return TicketSearchResult{Hits: []TicketSearchHit{good}}, errors.New("access denied")
	})
	req.DraftID, req.DraftRevision = got.DraftID, got.DraftRevision
	got, err = svc.runTicketTurn(context.Background(), user, list, req, nil, run, svc.ticketScope)
	if err != nil || len(got.Evidence) != 0 || !ticketHasWarning(got, "similar_search_unavailable") {
		t.Fatalf("revoked knowledge = %+v, %v", got, err)
	}
	other, err := store.UpsertWorkbenchUser("ou_another_user", "Another admin", model.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTicketDraft(other, list, got.DraftID); !errors.Is(err, ErrTicketDraftNotFound) {
		t.Fatalf("draft leaked to a different project admin: %v", err)
	}
	req.DraftRevision = got.DraftRevision
	scopeCalls := 0
	res, err := svc.runTicketTurn(context.Background(), user, list, req, nil, run, func(user *model.WorkbenchUser, list string) (ticketScope, error) {
		scopeCalls++
		if scopeCalls > 1 {
			return ticketScope{}, ErrViewerAuthRequired
		}
		return svc.ticketScope(user, list)
	})
	if !errors.Is(err, ErrViewerAuthRequired) || res.DraftID != "" || len(res.FieldChanges) != 0 {
		t.Fatalf("mid-turn source revoke = %+v, %v", res, err)
	}
}

func TestTicketAgentAttachmentsAreReadOnly(t *testing.T) {
	svc, _, user, list := ticketFixture(t)
	attachments := []ListAttachment{{Name: "日志.txt", Data: []byte("登录时系统返回错误 123")}}
	res, err := svc.runTicketTurn(context.Background(), user, list, TicketAgentRequest{}, attachments,
		ticketModel(t, `{"in_scope":true,"field_changes":{"标题":"登录时错误 123"}}`, func(req PiAgentRequest) {
			if len(req.Messages) != 1 || len(req.Messages[0].Parts) < 2 ||
				!strings.Contains(req.Messages[0].Parts[1].Text, "错误 123") {
				t.Errorf("attachment did not reach Pi as scoped input: %+v", req.Messages)
			}
		}), svc.ticketScope)
	if err != nil || res.FieldChanges["标题"] != "登录时错误 123" {
		t.Fatalf("attachment turn = %+v, %v", res, err)
	}
	_, err = svc.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{}, []ListAttachment{{Name: "empty.txt"}})
	if !errors.Is(err, ErrListRecordInput) {
		t.Fatalf("empty attachment accepted: %v", err)
	}
}

func ticketHasWarning(res TicketAgentResponse, code string) bool {
	return slices.ContainsFunc(res.Warnings, func(w TicketWarning) bool { return w.Code == code })
}

func TestTicketAgentRealModeRejectsPrivilegeFallback(t *testing.T) {
	svc, store, user, list := ticketFixture(t)
	realCfg := &config.AppConfig{Server: config.ServerConfig{DataDir: svc.cfg.Snapshot().Server.DataDir}}
	real := NewWorkbenchService(realCfg, store)
	if _, err := real.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{
		CurrentFields: map[string]string{"标题": "不应进入草稿"},
	}, nil); !errors.Is(err, ErrViewerAuthRequired) {
		t.Fatalf("administrator without a Feishu grant must not read the shared list cache: %v", err)
	}
}

func TestTicketAgentSourceRebindClearsDraftData(t *testing.T) {
	svc, store, user, list := ticketFixture(t)
	initial, err := svc.RunTicketTurn(context.Background(), user, list, TicketAgentRequest{
		CurrentFields: map[string]string{"标题": "旧数据源草稿"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateListDef(list, func(def *model.ListDef) { def.TableID = "tbl_different" }); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTicketDraft(user, list, initial.DraftID); !errors.Is(err, ErrViewerDataUnavailable) {
		t.Fatalf("rebound source without a snapshot must fail closed: %v", err)
	}
	if err := store.SaveListData(list, []model.ListField{{Name: "标题", Type: 1, Primary: true}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	res, err := svc.GetTicketDraft(user, list, initial.DraftID)
	if err != nil || len(res.Fields) != 0 || res.DraftRevision <= initial.DraftRevision || res.ReadyToSubmit {
		t.Fatalf("rebinding re-exposed old draft data: %+v, %v", res, err)
	}
}
