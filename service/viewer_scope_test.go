package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/model"
)

// This is a synthetic Feishu API, not a claim about a specific tenant's advanced ACL.
// It proves no cross-user cache reuse, no tenant fallback, and fail-closed behavior.
func TestViewerScopeIsolatesFeishuActorsAndCachesOnlyUserResults(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	deny := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		calls[token]++
		blocked := deny
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if blocked {
			w.WriteHeader(403)
			fmt.Fprint(w, "{\"code\":1254302,\"msg\":\"permission denied\"}")
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/tables"):
			fmt.Fprint(w, "{\"code\":0,\"data\":{\"items\":[]}}")
		case strings.HasSuffix(r.URL.Path, "/fields"):
			switch token {
			case "token-A":
				fmt.Fprint(w, "{\"code\":0,\"data\":{\"items\":[{\"field_name\":\"标题\",\"type\":1}]}}")
			case "token-B":
				fmt.Fprint(w, "{\"code\":0,\"data\":{\"items\":[{\"field_name\":\"标题\",\"type\":1},{\"field_name\":\"状态\",\"type\":1},{\"field_name\":\"row-only\",\"type\":1}]}}")
			default:
				w.WriteHeader(403)
				fmt.Fprint(w, "{\"code\":1254302,\"msg\":\"unknown identity\"}")
			}
		case strings.HasSuffix(r.URL.Path, "/records"):
			switch token {
			case "token-A":
				fmt.Fprint(w, "{\"code\":0,\"data\":{\"items\":[{\"record_id\":\"recA\",\"fields\":{\"标题\":\"only-A\"}}]}}")
			case "token-B":
				fmt.Fprint(w, "{\"code\":0,\"data\":{\"items\":[{\"record_id\":\"recB\",\"fields\":{\"标题\":\"only-B\",\"状态\":\"进行中\"}}]}}")
			default:
				w.WriteHeader(403)
				fmt.Fprint(w, "{\"code\":1254302,\"msg\":\"unknown identity\"}")
			}
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, "{\"code\":404,\"msg\":\"unexpected\"}")
		}
	}))
	defer srv.Close()
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	def, err := store.CreateListDef(model.ListDef{Name: "仅授权清单", AppToken: "bascnX", TableID: "tblX", TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveListData(def.ID, []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{
		{RecordID: "recA", Fields: map[string]string{"标题": "privileged A"}},
		{RecordID: "recB", Fields: map[string]string{"标题": "privileged B"}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ id, token string }{
		{"ou_scope_A", "token-A"}, {"ou_scope_B", "token-B"},
	} {
		if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: x.id, AccessToken: x.token, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := svc.ListDataForViewer(def.ID, "ou_scope_A", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Records) != 1 || a.Records[0].RecordID != "recA" || len(a.Fields) != 1 {
		t.Fatalf("A access scope mismatch: %+v", a)
	}
	b, err := svc.ListDataForViewer(def.ID, "ou_scope_B", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Records) != 1 || b.Records[0].RecordID != "recB" || len(b.Fields) != 3 {
		t.Fatalf("B access scope mismatch: %+v", b)
	}
	// A historical snapshot contains both records and a column unavailable to B.
	const convID = "snapshot-for-B"
	if err := store.AddConversation(&model.Conversation{ID: convID}); err != nil {
		t.Fatal(err)
	}
	snap := &model.ConversationSnapshot{ConversationID: convID, CreatedBy: "ou_scope_A", Items: []model.SnapshotItem{
		{ListID: def.ID, AppToken: def.AppToken, TableID: def.TableID, RecordID: "recA", Title: "hidden record"},
		{ListID: def.ID, AppToken: def.AppToken, TableID: def.TableID, RecordID: "recB", Title: "hidden title", Code: "hidden code", Fields: map[string]string{"标题": "historical", "secret": "hidden", "row-only": "hidden cell"}, Links: map[string]string{"secret": "hidden"}, Images: map[string][]model.ListImage{"secret": {{}}}},
	}}
	if err := store.SaveConversationSnapshot(convID, snap); err != nil {
		t.Fatal(err)
	}
	filtered, err := svc.GetConversationSnapshot(convID, "ou_scope_B", false)
	if err != nil || len(filtered.Items) != 1 {
		t.Fatalf("filtered snapshot %+v, %v", filtered, err)
	}
	item := filtered.Items[0]
	if item.RecordID != "recB" || item.Title != "historical" || item.Code != "" || len(item.Fields) != 1 || len(item.Links) != 0 || len(item.Images) != 0 || item.AppToken != "" || filtered.AppToken != "" {
		t.Fatalf("unexpected snapshot disclosure: %+v", filtered)
	}
	if saved := store.GetConversationSnapshot(convID); len(saved.Items) != 2 || len(saved.Items[1].Fields) != 3 {
		t.Fatal("redaction changed stored evidence")
	}
	var scoped []model.SourceItem
	var summary *model.Task
	svc.WithActor("ou_scope_A", func() {
		scoped, summary, err = svc.ScopedSourceItemsUnderActor("ou_scope_A", []model.SourceItem{{ListID: def.ID, RecordID: "recA"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 1 || scoped[0].Title != "only-A" || summary == nil || summary.Title != "only-A" {
		t.Fatalf("topic source not from user-visible record: %+v %+v", scoped, summary)
	}
	if len(summary.Fields) != 1 || summary.Fields["标题"] != "only-A" {
		t.Fatalf("topic contains hidden/shared fields: %+v", summary.Fields)
	}
	shared, _, _ := svc.ListData(def.ID)
	if len(shared.Records) != 2 {
		t.Fatalf("user refresh poisoned shared cache: %+v", shared)
	}
	mu.Lock()
	before := calls["token-A"]
	mu.Unlock()
	a.Records[0].Fields["标题"] = "MUTATED"
	again, err := svc.ListDataForViewer(def.ID, "ou_scope_A", false, false)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	after := calls["token-A"]
	mu.Unlock()
	if before != after {
		t.Fatal("second request did not hit user-only cache")
	}
	if again.Records[0].Fields["标题"] == "MUTATED" {
		t.Fatal("caller mutated cached snapshot")
	}
	svc.InvalidateViewerScope("ou_scope_A", def.ID)
	_, err = svc.ListDataForViewer(def.ID, "ou_scope_A", false, false)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	refetched := calls["token-A"]
	mu.Unlock()
	if refetched <= after {
		t.Fatal("invalidating scope did not refetch")
	}
	mu.Lock()
	deny = true
	mu.Unlock()
	svc.InvalidateViewerScope("ou_scope_A", def.ID)
	if _, err := svc.ListDataForViewer(def.ID, "ou_scope_A", false, false); !errors.Is(err, ErrViewerDataUnavailable) {
		t.Fatalf("user permission error must not fall back to privileged cache: %v", err)
	}
	if _, err := svc.ListDataForViewer(def.ID, "unknown_user", false, false); !errors.Is(err, ErrViewerAuthRequired) {
		t.Fatalf("missing user auth must fail closed: %v", err)
	}
}

func TestViewerScopeAndChatMemberBypassGlobalActorLockAndCoalesce(t *testing.T) {
	var isInChatCalls int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/members/is_in_chat"):
			time.Sleep(25 * time.Millisecond)
			mu.Lock()
			isInChatCalls++
			mu.Unlock()
			fmt.Fprint(w, `{"code":0,"data":{"is_in_chat":true}}`)
		case strings.HasSuffix(r.URL.Path, "/tables"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/fields"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
		case strings.HasSuffix(r.URL.Path, "/records"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"record_id":"rec1","fields":{"标题":"ok"}}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	def, err := store.CreateListDef(model.ListDef{Name: "并发测试表", AppToken: "app1", TableID: "tbl1", TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: "ou_parallel_1", AccessToken: "tok-parallel-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	// Hold global actorMu to simulate a slow background sync.
	svc.actorMu.Lock()
	defer svc.actorMu.Unlock()

	done := make(chan error, 1)
	go func() {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- svc.RequireChatMember("ou_parallel_1", "oc_abcdefghijklmnopqrstuvwxyz012345")
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.VisibleListDefs("ou_parallel_1", false)
			errs <- err
		}()
		wg.Wait()
		close(errs)
		for e := range errs {
			if e != nil {
				done <- e
				return
			}
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("user checks failed while actorMu held: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("user checks deadlocked/blocked behind global actorMu")
	}
	mu.Lock()
	calls := isInChatCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected concurrent RequireChatMember calls to coalesce to 1 remote call, got %d", calls)
	}
	_ = def
}

func TestVisibleListDefsUsesLightweightProbeAndSkipsUnconfigured(t *testing.T) {
	var mu sync.Mutex
	var recordQueries []string
	var fieldCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/fields"):
			mu.Lock()
			fieldCalls++
			mu.Unlock()
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
		case strings.HasSuffix(r.URL.Path, "/records"):
			mu.Lock()
			recordQueries = append(recordQueries, r.URL.RawQuery)
			mu.Unlock()
			if strings.Contains(r.URL.Path, "tblDenied") {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"code":1254302,"msg":"permission denied"}`)
				return
			}
			// Even if Feishu says has_more=true, VisibleListDefs must NOT paginate all pages.
			fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"page_token":"p2","items":[{"record_id":"rec1","fields":{"标题":"ok"}}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	if _, err := store.CreateListDef(model.ListDef{ID: model.DevListID, Name: "开发清单", Kind: model.ListKindDevelopment}); err != nil {
		t.Fatal(err)
	}
	okDef, err := store.CreateListDef(model.ListDef{Name: "问题清单", AppToken: "app1", TableID: "tblLarge", ViewID: "vew1", TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateListDef(model.ListDef{Name: "无权清单", AppToken: "app1", TableID: "tblDenied", TitleField: "标题"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: "ou_vis_1", AccessToken: "tok-vis-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	got, err := svc.VisibleListDefs("ou_vis_1", false)
	if err != nil {
		t.Fatalf("VisibleListDefs error: %v", err)
	}
	if len(got) != 1 || got[0].ID != okDef.ID {
		t.Fatalf("expected only %s visible, got %+v", okDef.ID, got)
	}
	if got[0].AppToken != "" || got[0].TableID != "" || got[0].SourceURL != "" {
		t.Fatalf("expected source tokens redacted for non-admin, got %+v", got[0])
	}
	mu.Lock()
	queries := append([]string(nil), recordQueries...)
	fc := fieldCalls
	mu.Unlock()
	if fc != 2 {
		t.Fatalf("expected 2 field calls (skipping unconfigured dev list), got %d", fc)
	}
	if len(queries) != 2 {
		t.Fatalf("expected exactly 2 single-page record probes without pagination, got %v", queries)
	}
	for _, q := range queries {
		if !strings.Contains(q, "page_size=1") || strings.Contains(q, "page_token=") {
			t.Fatalf("expected lightweight page_size=1 probe, got query %q", q)
		}
	}

	// Second call hits per-user visibility cache with zero remote requests.
	got2, err := svc.VisibleListDefs("ou_vis_1", false)
	if err != nil || len(got2) != 1 || got2[0].ID != okDef.ID {
		t.Fatalf("cached VisibleListDefs mismatch: %+v %v", got2, err)
	}
	mu.Lock()
	after := len(recordQueries)
	mu.Unlock()
	if after != 2 {
		t.Fatalf("expected cached visibility check to skip remote calls, got %d total queries", after)
	}
}

func TestViewerScopeProgressiveFirstPageAndDiskPersistence(t *testing.T) {
	page2Release := make(chan struct{})
	page2Started := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/fields"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
		case strings.HasSuffix(r.URL.Path, "/records"):
			mu.Lock()
			calls++
			mu.Unlock()
			pt := r.URL.Query().Get("page_token")
			if pt == "" {
				fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"page_token":"p2","items":[{"record_id":"rec1","fields":{"标题":"first-page-item"}}]}}`)
				return
			}
			select {
			case <-page2Started:
			default:
				close(page2Started)
			}
			<-page2Release
			fmt.Fprint(w, `{"code":0,"data":{"has_more":false,"items":[{"record_id":"rec2","fields":{"标题":"second-page-item"}}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	def, err := store.CreateListDef(model.ListDef{Name: "大表问题清单", AppToken: "appBig", TableID: "tblBig", TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: "ou_prog_1", AccessToken: "tok-prog-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	// First call returns page 1 immediately while page 2 is still pending.
	first, err := svc.ListDataForViewer(def.ID, "ou_prog_1", false, false)
	if err != nil {
		t.Fatalf("progressive first page failed: %v", err)
	}
	if !first.Partial || len(first.Records) != 1 || first.Records[0].RecordID != "rec1" {
		t.Fatalf("expected partial first page with rec1, got %+v", first)
	}
	if !svc.ViewerScopeRefreshing("ou_prog_1", def.ID) {
		t.Fatal("expected background full sync to remain in progress")
	}
	<-page2Started
	close(page2Release)

	// Wait for page 2 background completion.
	deadline := time.Now().Add(3 * time.Second)
	for svc.ViewerScopeRefreshing("ou_prog_1", def.ID) {
		if time.Now().After(deadline) {
			t.Fatal("background sync did not complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	full, err := svc.ListDataForViewer(def.ID, "ou_prog_1", false, false)
	if err != nil {
		t.Fatalf("full snapshot failed: %v", err)
	}
	if full.Partial || len(full.Records) != 2 {
		t.Fatalf("expected complete 2-record snapshot, got %+v", full)
	}

	// Simulate service restart (new in-memory maps, same disk store): must load persisted user cache without calling Feishu!
	svcRestart := NewWorkbenchService(cfg, store)
	mu.Lock()
	beforeRestartCalls := calls
	mu.Unlock()
	reloaded, err := svcRestart.ListDataForViewer(def.ID, "ou_prog_1", false, false)
	if err != nil {
		t.Fatalf("restarted ListDataForViewer failed: %v", err)
	}
	if len(reloaded.Records) != 2 || reloaded.Partial {
		t.Fatalf("expected persisted 2-record snapshot after restart, got %+v", reloaded)
	}
	mu.Lock()
	afterRestartCalls := calls
	mu.Unlock()
	if afterRestartCalls != beforeRestartCalls {
		t.Fatalf("expected persisted cache hit without Feishu calls, got %d -> %d", beforeRestartCalls, afterRestartCalls)
	}

	// Another user must NOT inherit ou_prog_1's persisted disk cache.
	if _, err := svcRestart.ListDataForViewer(def.ID, "ou_other_user", false, false); !errors.Is(err, ErrViewerAuthRequired) {
		t.Fatalf("other user must fail closed instead of reading persisted cache: %v", err)
	}

	// Invalidating scope clears persisted disk cache too.
	svcRestart.InvalidateViewerScope("ou_prog_1", def.ID)
	if persisted, _ := store.LoadViewerCache("ou_prog_1", def.ID); persisted != nil {
		t.Fatalf("expected InvalidateViewerScope to remove disk cache, still found %+v", persisted)
	}
}

func TestVisibleListDefsPersistsAcrossRestartAndSkipsViewID(t *testing.T) {
	var mu sync.Mutex
	var recordQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/fields"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
		case strings.HasSuffix(r.URL.Path, "/records"):
			mu.Lock()
			recordQueries = append(recordQueries, r.URL.RawQuery)
			mu.Unlock()
			fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"items":[{"record_id":"rec1","fields":{"标题":"ok"}}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = srv.URL
	def, err := store.CreateListDef(model.ListDef{Name: "九号问题清单", AppToken: "app1", TableID: "tblLarge", ViewID: "vew39Alpco", TitleField: "标题"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
		OpenID: "ou_vis_persist_1", AccessToken: "tok-vis-p1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	got, err := svc.VisibleListDefs("ou_vis_persist_1", false)
	if err != nil || len(got) != 1 || got[0].ID != def.ID {
		t.Fatalf("initial VisibleListDefs failed: %+v %v", got, err)
	}
	mu.Lock()
	if len(recordQueries) != 1 || strings.Contains(recordQueries[0], "view_id=") {
		t.Fatalf("expected viewless probe query, got %v", recordQueries)
	}
	beforeRestart := len(recordQueries)
	mu.Unlock()

	// After service restart, persisted visibility index restores immediately with zero remote calls.
	svcRestart := NewWorkbenchService(cfg, store)
	gotAfterRestart, err := svcRestart.VisibleListDefs("ou_vis_persist_1", false)
	if err != nil || len(gotAfterRestart) != 1 || gotAfterRestart[0].ID != def.ID {
		t.Fatalf("restarted VisibleListDefs failed: %+v %v", gotAfterRestart, err)
	}
	mu.Lock()
	afterRestart := len(recordQueries)
	mu.Unlock()
	if afterRestart != beforeRestart {
		t.Fatalf("expected persisted visibility index to avoid cold remote probe, got %d -> %d", beforeRestart, afterRestart)
	}

	// Clearing scope deletes persisted visibility too.
	svcRestart.InvalidateViewerScope("ou_vis_persist_1", def.ID)
	if vis, _ := store.LoadViewerVisibility("ou_vis_persist_1"); vis != nil && len(vis.Items) > 0 {
		t.Fatalf("expected InvalidateViewerScope to clear persisted visibility, got %+v", vis)
	}
}
