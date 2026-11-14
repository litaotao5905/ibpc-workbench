package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigCenterAttachmentProposalRequiresConfirmation(t *testing.T) {
	_, mux, admin, llm, cleanup := setupCC(t)
	defer cleanup()
	initial := do(mux, http.MethodPut, "/api/personal-config",
		`{"server":{"host":"old.example.test","password":"saved-secret-71"}}`, admin)
	if initial.Code != http.StatusOK {
		t.Fatal(initial.Body.String())
	}
	llm.replies = []string{
		toolCallReply("c1", "read_config", map[string]any{"item_id": "me.dev"}),
		toolCallReply("c2", "propose_change", map[string]any{
			"item_id": "me.dev",
			"patch": map[string]any{"server": map[string]any{
				"host": "example.test", "username": "dev", "password": "model-invented-secret",
			}},
		}),
		textReply("已根据附件生成配置提议。"),
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("request", `{"messages":[{"role":"user","content":""}]}`); err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct{ name, content string }{
		{"部署.md", "# SSH\n主机：example.test\n账号：dev"},
		{"截图.png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"},
		{"手册.pdf", "%PDF-1.7\nexample"},
	} {
		part, err := form.CreateFormFile("attachments", file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(file.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config-center/chat?stream=1", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.AddCookie(admin)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var result struct {
		Status   int
		Type     string
		Response struct {
			Code int
			Data struct {
				Proposals []struct {
					ID          string
					SecretSlots []string `json:"secret_slots"`
				}
			}
		}
	}
	dec := json.NewDecoder(w.Body)
	for result.Type != "result" {
		if err := dec.Decode(&result); err != nil {
			t.Fatalf("decode stream: %v, status=%d", err, w.Code)
		}
	}
	props := result.Response.Data.Proposals
	if result.Status != http.StatusOK || result.Response.Code != 0 || len(props) != 1 {
		t.Fatalf("unexpected reply: %+v", result)
	}
	if len(props[0].SecretSlots) != 1 || props[0].SecretSlots[0] != "server.password" {
		t.Fatalf("unexpected secret slots: %+v", props[0].SecretSlots)
	}
	if len(llm.bodies) != 3 {
		t.Fatalf("expected three model calls; got %d", len(llm.bodies))
	}
	for _, raw := range llm.bodies {
		for _, want := range []string{"example.test", "data:image/png;base64,", "data:application/pdf;base64,"} {
			if !strings.Contains(raw, want) {
				t.Errorf("attachment part missing: %q", want)
			}
		}
		if strings.Contains(raw, "saved-secret-71") {
			t.Fatal("saved SSH password sent to model")
		}
	}
	readHost := func() string {
		w := do(mux, http.MethodGet, "/api/personal-config", "", admin)
		return str(getPath(t, w, "data", "server", "host"))
	}
	if got := readHost(); got != "old.example.test" {
		t.Fatalf("unexpected host before confirmation: %q", got)
	}
	w = do(mux, http.MethodPost, "/api/config-center/proposals/"+props[0].ID+"/apply",
		`{"confirm":true}`, admin)
	if w.Code != http.StatusOK || str(getPath(t, w, "msg")) != "已生效" || readHost() != "example.test" {
		t.Fatalf("confirmation failed: %d %s", w.Code, w.Body.String())
	}
}

func TestConfigCenterRejectsUnsupportedAttachment(t *testing.T) {
	_, mux, admin, llm, cleanup := setupCC(t)
	defer cleanup()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("request", `{"messages":[{"role":"user","content":"分析这个文件"}]}`); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("attachments", "unsupported.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte{0x00, 0xff}); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config-center/chat?stream=1", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.AddCookie(admin)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "无法识别") || len(llm.bodies) != 0 {
		t.Fatalf("unsupported attachment should be rejected before AI: %d %s", w.Code, w.Body.String())
	}
}
