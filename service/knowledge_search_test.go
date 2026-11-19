package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

type knowledgeTransport func(*http.Request) (*http.Response, error)

func (f knowledgeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const (
	viewerKnowledgeA = "ou_knowledge_A"
	viewerKnowledgeB = "ou_knowledge_B"
)

type knowledgeFeishu struct {
	rows      map[string][]model.ListRecord
	fields    map[string][]string
	revision  int
	failCode  int
	listReads int
	afterCite func()
	noLinks   bool
	badPage   bool
}

func (f *knowledgeFeishu) response(t *testing.T, req *http.Request) (*http.Response, error) {
	t.Helper()
	user := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	fields, ok := f.fields[user]
	if !ok {
		t.Errorf("unexpected Feishu identity: %q", user)
		return nil, errors.New("unexpected identity")
	}
	var data any
	switch {
	case strings.HasSuffix(req.URL.Path, "/tables"):
		data = map[string]any{"items": []any{map[string]any{"table_id": "tblKnowledge", "revision": f.revision}}}
	case strings.HasSuffix(req.URL.Path, "/fields"):
		items := make([]any, 0, len(fields))
		for _, field := range fields {
			items = append(items, map[string]any{"field_name": field, "type": 1})
		}
		data = map[string]any{"items": items}
	case strings.HasSuffix(req.URL.Path, "/records"):
		f.listReads++
		if f.failCode != 0 {
			return knowledgeAPIResponse(f.failCode, map[string]any{"code": 1254302, "msg": "unverified"})
		}
		if req.URL.Query().Get("page_size") != "200" || req.URL.Query().Get("view_id") != "vewKnowledge" {
			t.Errorf("invalid record query: %v", req.URL.Query())
		}
		rows := f.rows[user]
		hasMore := len(rows) > 200 && req.URL.Query().Get("page_token") == ""
		pageToken := ""
		if req.URL.Query().Get("page_token") == "next" {
			rows = rows[200:]
		}
		if hasMore {
			rows = rows[:200]
			pageToken = "next"
		}
		if f.badPage {
			hasMore, pageToken = true, ""
		}
		data = map[string]any{"items": rows, "has_more": hasMore, "page_token": pageToken}
	case strings.HasSuffix(req.URL.Path, "/records/batch_get"):
		var body struct {
			IDs    []string `json:"record_ids"`
			Shared bool     `json:"with_shared_url"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		if req.Method != http.MethodPost || !body.Shared {
			t.Errorf("invalid citation request: %s %+v", req.Method, body)
		}
		records := []map[string]string{}
		visible := make(map[string]bool)
		for _, row := range f.rows[user] {
			visible[row.RecordID] = true
		}
		for _, id := range body.IDs {
			if !visible[id] {
				continue
			}
			if !f.noLinks {
				records = append(records, map[string]string{"record_id": id, "shared_url": "https://test.feishu.cn/record/" + id})
			}
		}
		data = map[string]any{"records": records}
		if f.afterCite != nil {
			f.afterCite()
		}
	default:
		t.Errorf("unexpected Feishu request: %s", req.URL.Path)
		return nil, errors.New("unexpected request")
	}
	return knowledgeAPIResponse(http.StatusOK, map[string]any{"code": 0, "data": data})
}

func knowledgeAPIResponse(status int, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

func setupKnowledgeSearch(t *testing.T) (*WorkbenchService, string, *knowledgeFeishu) {
	t.Helper()
	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = "https://feishu.test"
	fake := &knowledgeFeishu{
		rows: map[string][]model.ListRecord{
			viewerKnowledgeA: {{RecordID: "recA", Fields: map[string]string{"标题": "支付 Client", "私有": "hidden from A"}}},
			viewerKnowledgeB: {{RecordID: "recB", Fields: map[string]string{"标题": "支付 Client", "私有": "only B"}}},
		},
		fields:   map[string][]string{viewerKnowledgeA: {"标题"}, viewerKnowledgeB: {"标题", "私有"}},
		revision: 7,
	}
	// The production Feishu client still creates requests, uses personal bearer
	// credentials, and parses HTTP responses. This fixture needs no TCP socket.
	old := http.DefaultTransport
	http.DefaultTransport = knowledgeTransport(func(r *http.Request) (*http.Response, error) { return fake.response(t, r) })
	t.Cleanup(func() { http.DefaultTransport = old })
	project := svc.GetProject("default")
	project.MemberIDs = []string{viewerKnowledgeA, viewerKnowledgeB}
	if err := svc.projectStore.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, user := range project.MemberIDs {
		if _, err := svc.UpsertWorkbenchUser(user, user, model.RoleMember); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: user, AccessToken: user, ExpiresAt: now.Add(time.Hour), AuthorizedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	// Pretend an unrelated privileged identity is already attached to the shared client.
	svc.client.SetUserAuth(&model.FeishuUserAuth{OpenID: "ou_admin", AccessToken: "admin-token", ExpiresAt: now.Add(time.Hour)})
	def, err := store.CreateListDef(model.ListDef{Name: "Knowledge test", AppToken: "basKnowledge", TableID: "tblKnowledge", ViewID: "vewKnowledge"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveListData(def.ID, []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{
		{RecordID: "recAdmin", Fields: map[string]string{"标题": "privileged only"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	return svc, def.ID, fake
}

func allowKnowledgeFeature(_ context.Context, _ *model.Project, _ *model.WorkbenchUser, feature string) bool {
	return feature == "test-feature"
}

func knowledgeScope(source string) knowledge.Scope {
	return knowledge.Scope{Feature: "test-feature", SourceIDs: []string{source}, SourceTypes: []knowledge.SourceType{knowledge.SourceList}}
}

func requireKnowledgeDenied(t *testing.T, result knowledge.Result, err error) {
	t.Helper()
	if !errors.Is(err, knowledge.ErrAccessDenied) || !reflect.DeepEqual(result, knowledge.Result{}) {
		t.Fatalf("expected a closed denial with no evidence or metadata, got %+v and %v", result, err)
	}
}

func TestKnowledgeSearchViewerIsolation(t *testing.T) {
	svc, source, fake := setupKnowledgeSearch(t)
	search := svc.NewKnowledgeSearcher(allowKnowledgeFeature)
	query := knowledge.Query{Text: "支付 cLIENT", Fields: map[string]string{"标题": "支付 Client"}}
	for _, tc := range []struct{ user, id, private string }{{viewerKnowledgeA, "recA", ""}, {viewerKnowledgeB, "recB", "only B"}} {
		result, err := search.AuthorizedSearch(context.Background(), "default", tc.user, knowledgeScope(source), query)
		if err != nil || result.Coverage != knowledge.CoverageComplete || len(result.Sources) != 1 || len(result.Hits) != 1 {
			t.Fatalf("search for %s: %+v, %v", tc.user, result, err)
		}
		hit := result.Hits[0]
		if hit.RecordID != tc.id || hit.URL != "https://test.feishu.cn/record/"+tc.id ||
			hit.Fields["私有"] != tc.private || hit.OpenID != tc.user || hit.ProjectID != "default" || hit.SourceID != source ||
			hit.Version.Revision != "7" || hit.Version.Digest == "" {
			t.Fatalf("wrong viewer projection or provenance: %+v", hit)
		}
		hit.Fields["标题"] = "caller mutation"
	}
	if fake.listReads != 4 {
		t.Fatalf("expected two live record reads for each user, got %d", fake.listReads)
	}
	for _, text := range []string{"privileged only", "hidden from A", "only B", "caller mutation"} {
		result, err := search.AuthorizedSearch(context.Background(), "default", viewerKnowledgeA, knowledgeScope(source), knowledge.Query{Text: text})
		if err != nil || len(result.Hits) != 0 {
			t.Fatalf("unexpected hit for %q: %+v, %v", text, result, err)
		}
	}
}

func TestKnowledgeSearchRechecksPermissions(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		fail func(*testing.T, *WorkbenchService, *knowledgeFeishu, *bool)
	}{
		{"source revoked", func(_ *testing.T, _ *WorkbenchService, f *knowledgeFeishu, _ *bool) { f.failCode = 403 }},
		{"source unavailable", func(_ *testing.T, _ *WorkbenchService, f *knowledgeFeishu, _ *bool) { f.failCode = 503 }},
		{"project revoked", func(t *testing.T, s *WorkbenchService, _ *knowledgeFeishu, _ *bool) {
			project := s.GetProject("default")
			project.MemberIDs = nil
			if err := s.projectStore.SaveProject(project); err != nil {
				t.Fatal(err)
			}
		}},
		{"feature revoked", func(_ *testing.T, _ *WorkbenchService, _ *knowledgeFeishu, feature *bool) { *feature = false }},
		{"personal grant revoked", func(t *testing.T, s *WorkbenchService, _ *knowledgeFeishu, _ *bool) {
			if err := s.ClearUserAuth(viewerKnowledgeA); err != nil {
				t.Fatal(err)
			}
		}},
		{"column revoked", func(_ *testing.T, _ *WorkbenchService, f *knowledgeFeishu, _ *bool) {
			f.fields[viewerKnowledgeA] = nil
		}},
		{"row revoked", func(_ *testing.T, _ *WorkbenchService, f *knowledgeFeishu, _ *bool) {
			f.rows[viewerKnowledgeA] = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, source, f := setupKnowledgeSearch(t)
			feature := true
			search := svc.NewKnowledgeSearcher(func(context.Context, *model.Project, *model.WorkbenchUser, string) bool { return feature })
			run := func() (knowledge.Result, error) {
				return search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, knowledgeScope(source), knowledge.Query{})
			}
			if result, err := run(); err != nil || len(result.Hits) != 1 {
				t.Fatalf("could not prime a verified index: %+v %v", result, err)
			}
			f.afterCite = func() {
				f.afterCite = nil
				tc.fail(t, svc, f, &feature)
			}
			result, err := run()
			requireKnowledgeDenied(t, result, err)
		})
	}
}

func TestKnowledgeSearchProjectAndFeatureBoundary(t *testing.T) {
	ctx := context.Background()
	svc, source, fake := setupKnowledgeSearch(t)
	other := &model.Project{ID: "other", Name: "Other", MemberIDs: []string{viewerKnowledgeA}}
	if err := svc.projectStore.SaveProject(other); err != nil {
		t.Fatal(err)
	}
	search := svc.NewKnowledgeSearcher(allowKnowledgeFeature)
	result, err := search.AuthorizedSearch(ctx, other.ID, viewerKnowledgeA, knowledgeScope(source), knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	scope := knowledgeScope(source)
	scope.Feature = "unknown-feature"
	result, err = search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, scope, knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	result, err = search.AuthorizedSearch(ctx, "default", viewerKnowledgeA, knowledgeScope("foreign-list"), knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	result, err = svc.NewKnowledgeSearcher(nil).AuthorizedSearch(ctx, "default", viewerKnowledgeA, knowledgeScope(source), knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	if fake.listReads != 0 {
		t.Fatalf("invalid scope triggered %d Feishu record reads", fake.listReads)
	}
	child, _, err := svc.ProjectService(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err = child.NewKnowledgeSearcher(allowKnowledgeFeature).AuthorizedSearch(ctx, other.ID, viewerKnowledgeA, knowledgeScope(source), knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
}

func TestKnowledgeSearchPartialAndIncrementalCoverage(t *testing.T) {
	svc, source, fake := setupKnowledgeSearch(t)
	search := svc.NewKnowledgeSearcher(allowKnowledgeFeature)
	rows := make([]model.ListRecord, 201)
	for i := range rows {
		rows[i] = model.ListRecord{RecordID: fmt.Sprintf("rec%03d", i), Fields: map[string]string{"标题": fmt.Sprintf("Item %03d", i)}, LastModifiedTime: 1760000000000}
	}
	fake.rows[viewerKnowledgeA] = rows
	scope := knowledgeScope(source)
	run := func(text string) knowledge.Result {
		result, err := search.AuthorizedSearch(context.Background(), "default", viewerKnowledgeA, scope, knowledge.Query{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if full := run("item 200"); full.Coverage != knowledge.CoverageComplete || len(full.Hits) != 1 || fake.listReads != 4 {
		t.Fatalf("expected page two in full search: %+v (reads %d)", full, fake.listReads)
	}
	scope.FirstPageOnly = true
	if partial := run("item 200"); partial.Coverage != knowledge.CoveragePartial || partial.Sources[0].Coverage != knowledge.CoveragePartial ||
		len(partial.Hits) != 0 || fake.listReads != 6 {
		t.Fatalf("partial search reused old full records: %+v (reads %d)", partial, fake.listReads)
	}
	if partial := run("Item 000"); len(partial.Hits) != 1 || partial.Hits[0].Version.LastModified.IsZero() {
		t.Fatalf("partial search discarded verified first-page record: %+v", partial)
	}
	scope.FirstPageOnly = false
	prior := run("Item 001")
	// Replace one row and change another without changing count, revision, or watermark.
	rows[0] = model.ListRecord{RecordID: "recNew", Fields: map[string]string{"标题": "Added"}}
	rows[1].Fields["标题"] = "Edited"
	if deleted := run("Item 000"); len(deleted.Hits) != 0 {
		t.Fatalf("deleted row remained searchable: %+v", deleted)
	}
	if added := run("Added"); len(added.Hits) != 1 || added.Hits[0].RecordID != "recNew" {
		t.Fatalf("same-count addition not indexed: %+v", added)
	}
	changed := run("Edited")
	repeat := run("Edited")
	if len(changed.Hits) != 1 || changed.Hits[0].Version.Digest == prior.Hits[0].Version.Digest ||
		repeat.Hits[0].Version != changed.Hits[0].Version || repeat.Sources[0].Version != changed.Sources[0].Version {
		t.Fatalf("change or idempotence not reflected: %+v, %+v", changed, repeat)
	}
	fake.fields[viewerKnowledgeA] = nil
	if revoked := run("Edited"); len(revoked.Hits) != 0 || revoked.Sources[0].Version.Digest == changed.Sources[0].Version.Digest {
		t.Fatalf("former column remained indexed: %+v", revoked)
	}
	fake.fields[viewerKnowledgeA] = []string{"标题"}
	fake.noLinks = true
	result, err := search.AuthorizedSearch(context.Background(), "default", viewerKnowledgeA, scope, knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
	fake.noLinks = false
	fake.badPage = true
	result, err = search.AuthorizedSearch(context.Background(), "default", viewerKnowledgeA, scope, knowledge.Query{})
	requireKnowledgeDenied(t, result, err)
}
