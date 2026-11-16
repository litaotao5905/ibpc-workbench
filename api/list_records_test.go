package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestListRecordCreateAndAIAssist(t *testing.T) {
	const token = "2030be93-b8fa-4d3b-90e2-bec1aa7c5912"
	var creates atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The new scope gate requires an actual user-token GET before any write.
		if r.Method == http.MethodGet {
			switch {
			case strings.HasSuffix(r.URL.Path, "/tables"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			case strings.HasSuffix(r.URL.Path, "/fields"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1},{"field_name":"数量","type":2},{"field_name":"日期","type":5},{"field_name":"优先级","type":3,"property":{"options":[{"name":"高"},{"name":"低"}]}},{"field_name":"公式列","type":20}]}}`)
			case strings.HasSuffix(r.URL.Path, "/records"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			default:
				http.NotFound(w, r)
			}
			return
		}
		switch r.URL.Path {
		case "/chat/completions":
			var input struct{ Messages []service.ChatMessage }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) != 2 ||
				!strings.Contains(input.Messages[1].Content, "高") || strings.Contains(input.Messages[1].Content, "公式列") {
				t.Errorf("unexpected AI input: %+v %v", input, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
				"content": "```json\n{\"标题\":\"出错\",\"数量\":12,\"日期\":\"2026-11-13\",\"优先级\":\"无效\",\"公式列\":\"忽略\"}\n```",
			}}}})
		case "/open-apis/bitable/v1/apps/base123/tables/tbl123/records":
			creates.Add(1)
			var req struct{ Fields map[string]any }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost ||
				r.URL.Query().Get("client_token") != token || r.Header.Get("Authorization") != "Bearer mock-personal" ||
				req.Fields["标题"] != "出错" || req.Fields["数量"] != float64(12) || req.Fields["优先级"] != "高" {
				t.Errorf("unexpected record request: %s %s %+v %v", r.Method, r.URL, req, err)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"record":{"record_id":"rec_created","fields":{"标题":"出错","数量":12,"优先级":"高"}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{Server: config.ServerConfig{DataDir: dir}, Feishu: config.FeishuConfig{BaseURL: remote.URL}}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "mock-personal", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "test-key", Model: "test"}); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "需求", Editable: true, AppToken: "base123", TableID: "tbl123"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{
		{Name: "标题", Type: 1}, {Name: "数量", Type: 2}, {Name: "日期", Type: 5},
		{Name: "优先级", Type: 3, Options: []string{"高", "低"}}, {Name: "公式列", Type: 20, ReadOnly: true},
	}
	if err := store.SaveListData(list.ID, fields, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWorkbenchService(cfg, store)
	h := NewHandler(cfg, svc)
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	path := "/api/lists/" + list.ID

	w := do(mux, http.MethodPost, path+"/ai-assist", `{"text":"数量 12，优先级高，标题出错"}`, nil)
	if w.Code != http.StatusOK || str(getPath(t, w, "data", "fields", "标题")) != "出错" ||
		str(getPath(t, w, "data", "fields", "数量")) != "12" || strings.Contains(w.Body.String(), "公式列") ||
		str(getPath(t, w, "data", "fields", "日期")) != "2026-11-13" || strings.Contains(w.Body.String(), "优先级") || creates.Load() != 0 {
		t.Fatalf("unexpected AI draft response: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"fields":{"公式列":"只读"}}`, `{"fields":{"数量":"NaN"}}`, `{"fields":{"优先级":"无效"}}`} {
		if w := do(mux, http.MethodPost, path+"/records", body, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid field status: %d %s", w.Code, w.Body.String())
		}
	}
	for i := 0; i < 2; i++ {
		body := `{"client_token":"` + token + `","fields":{"标题":"出错","数量":"12","优先级":"高"}}`
		w := do(mux, http.MethodPost, path+"/records", body, nil)
		if w.Code != http.StatusCreated || str(getPath(t, w, "data", "record", "record_id")) != "rec_created" {
			t.Fatalf("create record: %d %s", w.Code, w.Body.String())
		}
	}
	cache := store.GetListCache(list.ID)
	if creates.Load() != 2 || len(cache.Records) != 1 || cache.Records[0].Fields["数量"] != "12" {
		t.Fatalf("unexpected cached records: %+v", cache.Records)
	}
	if _, err := store.UpdateListDef(list.ID, func(def *model.ListDef) { def.Editable = false }); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"/records", "/ai-assist"} {
		if w := do(mux, http.MethodPost, path+endpoint, `{}`, nil); w.Code != http.StatusForbidden {
			t.Fatalf("read-only list: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestListRecordAttachmentDraftAndSave(t *testing.T) {
	const clientToken = "2030be93-b8fa-4d3b-90e2-bec1aa7c5912"
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	pdf := []byte("%PDF-1.7\nexample")
	var assists, uploads, creates atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			switch {
			case strings.HasSuffix(r.URL.Path, "/tables"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			case strings.HasSuffix(r.URL.Path, "/fields"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1},{"field_name":"截图","type":17}]}}`)
			case strings.HasSuffix(r.URL.Path, "/records"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			default:
				http.NotFound(w, r)
			}
			return
		}
		switch r.URL.Path {
		case "/chat/completions":
			assists.Add(1)
			var body struct {
				Messages []struct{ Content json.RawMessage }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 2 {
				t.Errorf("invalid model request: %v", err)
				break
			}
			var parts []map[string]any
			if err := json.Unmarshal(body.Messages[1].Content, &parts); err != nil || len(parts) != 4 {
				t.Errorf("expected schema, image, PDF and text parts: %s (%v)", body.Messages[1].Content, err)
				break
			}
			if parts[1]["type"] != "image_url" || parts[2]["type"] != "file" || parts[3]["type"] != "text" ||
				!strings.Contains(string(body.Messages[1].Content), "data:image/png;base64,") ||
				!strings.Contains(string(body.Messages[1].Content), "console failure") {
				t.Errorf("invalid attachment content: %s", body.Messages[1].Content)
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"标题\":\"登录异常\"}"}}]}`))
		case "/open-apis/drive/v1/medias/upload_all":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("invalid remote upload: %v", err)
				break
			}
			defer r.MultipartForm.RemoveAll()
			n := uploads.Add(1)
			want := "bitable_file"
			if n == 1 {
				want = "bitable_image"
			}
			if r.FormValue("parent_node") != "base123" || r.FormValue("parent_type") != want ||
				r.Header.Get("Authorization") != "Bearer mock-personal" {
				t.Errorf("unexpected attachment target or identity: %v", r.MultipartForm.Value)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"file_token": fmt.Sprintf("box_%d", n)}})
		case "/open-apis/bitable/v1/apps/base123/tables/tbl123/records":
			creates.Add(1)
			var req struct{ Fields map[string]json.RawMessage }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Query().Get("client_token") != clientToken ||
				string(req.Fields["截图"]) != `[{"file_token":"box_1"},{"file_token":"box_2"},{"file_token":"box_3"}]` {
				t.Errorf("invalid saved record: %+v %v", req, err)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"record":{"record_id":"rec_created","fields":{"标题":"登录异常"}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	dir := t.TempDir()
	cfg := &config.AppConfig{Server: config.ServerConfig{DataDir: dir}, Feishu: config.FeishuConfig{BaseURL: remote.URL}}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: model.SeedAdminOpenID, AccessToken: "mock-personal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "test", Model: "vision"}); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "Bug", Editable: true, AppToken: "base123", TableID: "tbl123"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveListData(list.ID, []model.ListField{{Name: "标题", Type: 1}, {Name: "截图", Type: 17}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(cfg, service.NewWorkbenchService(cfg, store))
	grantTestAdmin(h, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	post := func(action string, values map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for key, value := range values {
			if err := writer.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
		for _, file := range []struct {
			name string
			data []byte
		}{
			{"login.png", png}, {"PRD.pdf", pdf}, {"log.txt", []byte("console failure")},
		} {
			part, err := writer.CreateFormFile("attachments", file.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(file.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/lists/"+list.ID+"/"+action, &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	draft := post("ai-assist", nil)
	if draft.Code != http.StatusOK || getPath(t, draft, "data", "fields", "标题") != "登录异常" || assists.Load() != 1 || uploads.Load() != 0 {
		t.Fatalf("unexpected draft: %d %s", draft.Code, draft.Body.String())
	}
	fields := map[string]string{"fields": `{"标题":"登录异常"}`, "client_token": clientToken, "attachment_field": "标题"}
	if bad := post("records", fields); bad.Code != http.StatusBadRequest || uploads.Load() != 0 {
		t.Fatalf("invalid field should fail before uploading: %d %s", bad.Code, bad.Body.String())
	}
	fields["attachment_field"] = "截图"
	for range 2 {
		if w := post("records", fields); w.Code != http.StatusCreated {
			t.Fatalf("create with files: %d %s", w.Code, w.Body.String())
		}
	}
	images := store.GetListCache(list.ID).Records[0].Images["截图"]
	if len(images) != 1 || images[0].Name != "login.png" || !strings.HasSuffix(images[0].URL, "/medias/box_1/download") {
		t.Fatalf("uploaded image missing from record preview: %+v", images)
	}
	if uploads.Load() != 3 || creates.Load() != 2 || len(store.GetListCache(list.ID).Records) != 1 {
		t.Fatalf("retry should reuse uploads and cache one record, got %d uploads and %d create calls", uploads.Load(), creates.Load())
	}
}

func TestListAIAssistUsesMemberVisibleFieldsOnly(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			auth := r.Header.Get("Authorization")
			switch {
			case strings.HasSuffix(r.URL.Path, "/tables"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			case strings.HasSuffix(r.URL.Path, "/fields"):
				if auth != "Bearer tok-member" {
					w.WriteHeader(403)
					fmt.Fprint(w, `{"code":1254302,"msg":"forbidden"}`)
					return
				}
				// Member only sees 标题 and 状态(待处理), NOT 管理员隐藏列 or option 已关闭.
				fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1},{"field_name":"状态","type":3,"property":{"options":[{"name":"待处理"}]}}]}}`)
			case strings.HasSuffix(r.URL.Path, "/records"):
				fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
			default:
				http.NotFound(w, r)
			}
			return
		}
		if r.URL.Path == "/chat/completions" {
			var input struct{ Messages []service.ChatMessage }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) < 2 {
				t.Errorf("invalid model payload: %v", err)
				w.WriteHeader(400)
				return
			}
			userPrompt := input.Messages[1].Content
			if strings.Contains(userPrompt, "管理员隐藏列") || strings.Contains(userPrompt, "已关闭") {
				t.Errorf("member AI prompt leaked hidden admin column/option: %s", userPrompt)
			}
			if !strings.Contains(userPrompt, "待处理") {
				t.Errorf("member AI prompt missing visible option: %s", userPrompt)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
				"content": `{"标题":"成员可见报错","状态":"待处理","管理员隐藏列":"泄露值"}`,
			}}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer remote.Close()

	dir := t.TempDir()
	cfg := &config.AppConfig{Server: config.ServerConfig{DataDir: dir}, Feishu: config.FeishuConfig{BaseURL: remote.URL}}
	store, err := storage.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIConfig(model.AIConfig{BaseURL: remote.URL, APIKey: "k", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	memberID := "ou_member_assist_1"
	if _, err := store.UpsertWorkbenchUser(memberID, "成员A", model.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUserAuth(&model.FeishuUserAuth{OpenID: memberID, AccessToken: "tok-member", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "问题清单", Editable: true, AppToken: "appM", TableID: "tblM"})
	if err != nil {
		t.Fatal(err)
	}
	// Shared admin cache contains hidden column & option that member must never see.
	adminFields := []model.ListField{
		{Name: "标题", Type: 1},
		{Name: "状态", Type: 3, Options: []string{"待处理", "已关闭"}},
		{Name: "管理员隐藏列", Type: 1},
	}
	if err := store.SaveListData(list.ID, adminFields, nil, time.Now()); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(cfg, service.NewWorkbenchService(cfg, store))
	h.assumeUser = &model.WorkbenchUser{OpenID: memberID, Name: "成员A", Role: model.RoleMember}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	w := do(mux, http.MethodPost, "/api/lists/"+list.ID+"/ai-assist", `{"text":"页面打不开"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected member ai-assist 200, got %d %s", w.Code, w.Body.String())
	}
	if got := str(getPath(t, w, "data", "fields", "标题")); got != "成员可见报错" {
		t.Fatalf("unexpected 标题: %q", got)
	}
	if got := str(getPath(t, w, "data", "fields", "状态")); got != "待处理" {
		t.Fatalf("unexpected 状态: %q", got)
	}
	if strings.Contains(w.Body.String(), "管理员隐藏列") {
		t.Fatalf("response leaked hidden column: %s", w.Body.String())
	}

	// Unauthenticated Feishu personal token fails closed with 401 need_auth.
	if err := store.DeleteUserAuth(memberID); err != nil {
		t.Fatal(err)
	}
	w2 := do(mux, http.MethodPost, "/api/lists/"+list.ID+"/ai-assist", `{"text":"页面打不开"}`, nil)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when member has no Feishu auth, got %d %s", w2.Code, w2.Body.String())
	}
}
