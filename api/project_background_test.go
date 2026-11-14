package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectBackgroundLifecycleAndConnectionCheck(t *testing.T) {
	h, mux, _, _ := newAuthStack(t, true)
	admin := mockAdminCookie(t, mux)
	member := memberCookie(t, h, testMemberOne, "项目成员")
	outsider := memberCookie(t, h, testMemberTwo, "其他项目成员")

	upload := func(body string, files map[string][]byte, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		if err := form.WriteField("request", body); err != nil {
			t.Fatal(err)
		}
		for name, data := range files {
			part, err := form.CreateFormFile("attachments", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/projects", &buf)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	var doc bytes.Buffer
	z := zip.NewWriter(&doc)
	xml, err := z.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(xml, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>批次接口实施范围</w:t></w:r></w:p></w:body></w:document>`); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	created := upload(`{"name":"接口项目","group_chat_id":"oc_background","member_ids":["`+testMemberOne+`"]}`,
		map[string][]byte{"scope.md": []byte("SAP ERP 接口实施"), "constraints.docx": doc.Bytes()}, admin)
	if created.Code != 200 {
		t.Fatal(created.Body.String())
	}
	id := str(getPath(t, created, "data", "id"))
	project := h.svc.GetProject(id)
	if len(project.BackgroundFiles) != 2 {
		t.Fatalf("files = %+v", project.BackgroundFiles)
	}
	var markdownID string
	for _, file := range project.BackgroundFiles {
		if file.Name == "scope.md" {
			markdownID = file.ID
		}
	}
	link := "/api/project-background/" + markdownID + "?project_id=" + id + "&preview=1"
	if w := do(mux, http.MethodGet, link, "", member); w.Code != 200 || !strings.Contains(w.Body.String(), "SAP ERP") ||
		w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("preview = %d %q", w.Code, w.Body)
	}
	if w := do(mux, http.MethodGet, link, "", outsider); w.Code != http.StatusNotFound {
		t.Fatalf("outside project preview = %d", w.Code)
	}
	if w := do(mux, http.MethodGet, "/api/project-background/"+markdownID, "", admin); w.Code != http.StatusNotFound {
		t.Fatalf("file from wrong project = %d", w.Code)
	}
	pdf := projectBackgroundPDFFixture("APRICOT742 requires SAP connectivity")
	metadata := `{"id":"` + id + `","name":"接口项目"}`
	if w := upload(metadata, map[string][]byte{"bad.docx": []byte("%PDF-1.5")}, admin); w.Code != http.StatusBadRequest ||
		len(h.svc.GetProject(id).BackgroundFiles) != 2 {
		t.Fatalf("invalid upload committed: %d", w.Code)
	}
	if w := upload(metadata, map[string][]byte{"flow.pdf": pdf}, outsider); w.Code != http.StatusForbidden {
		t.Fatalf("member without manage permission uploaded: %d", w.Code)
	}
	if w := upload(metadata, map[string][]byte{"flow.pdf": pdf}, admin); w.Code != 200 ||
		len(h.svc.GetProject(id).BackgroundFiles) != 3 {
		t.Fatalf("append: %d %s", w.Code, w.Body)
	}
	if w := do(mux, http.MethodPost, "/api/projects", metadata, admin); w.Code != 200 ||
		len(h.svc.GetProject(id).BackgroundFiles) != 3 {
		t.Fatal("metadata edit dropped attachments")
	}

	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		text := string(data)
		if err != nil || !strings.Contains(text, "SAP ERP") || !strings.Contains(text, "批次接口实施范围") ||
			!strings.Contains(text, "APRICOT742 requires SAP connectivity") || strings.Contains(text, "data:application/pdf;base64,") ||
			strings.Contains(text, "private-sap.example") || strings.Contains(text, "never-send-this-secret") {
			t.Error("missing background context or private data leaked to the model")
		}
		textReply := `{"missing":["SAP 系统编号"]}`
		if strings.Contains(text, "提炼项目背景事实") {
			textReply = "本项目实施 SAP 批次接口。"
		} else if !strings.Contains(text, `sap_host\":true`) {
			t.Error("missing non-secret SAP host presence flag")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]string{"content": textReply},
		}}})
	}))
	defer ai.Close()
	if w := do(mux, http.MethodPut, "/api/ai-config", `{"base_url":"`+ai.URL+`","api_key":"mock","model":"mock"}`, admin); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	const draft = `{"server":{"password":"never-send-this-secret"},"connection_notes":"SAP 主机：private-sap.example"}`
	check := "/api/project-profile/check"
	requestProject := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Workbench-Project", id)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if w := requestProject(http.MethodPost, check, draft, outsider); w.Code != http.StatusNotFound {
		t.Fatalf("outsider ran project check: %d", w.Code)
	}
	if w := requestProject(http.MethodPost, check, draft, member); w.Code != 200 || !strings.Contains(w.Body.String(), "SAP 系统编号") {
		t.Fatalf("missing-fields result: %d %s", w.Code, w.Body)
	}
	if w := requestProject(http.MethodGet, "/api/project-profile?edit=1", "", member); strings.Contains(w.Body.String(), "private-sap") {
		t.Fatal("check unexpectedly saved the draft")
	}
	if w := requestProject(http.MethodPut, "/api/project-profile?edit=1", draft, member); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "private-sap") || strings.Contains(w.Body.String(), "never-send-this-secret") {
		t.Fatalf("editor save: %d %s", w.Code, w.Body)
	}
	if w := requestProject(http.MethodGet, "/api/project-profile", "", member); strings.Contains(w.Body.String(), "private-sap") {
		t.Fatal("ordinary profile read exposed a private note")
	}
	if w := requestProject(http.MethodPost, "/api/project-background-brief", "{}", member); w.Code != 200 || !strings.Contains(w.Body.String(), "SAP 批次接口") {
		t.Fatalf("background brief: %d %s", w.Code, w.Body)
	}
	if w := do(mux, http.MethodPost, "/api/projects", `{"id":"`+id+`","name":"接口项目","remove_background_ids":["`+markdownID+`"]}`, admin); w.Code != 200 ||
		len(h.svc.GetProject(id).BackgroundFiles) != 2 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := do(mux, http.MethodGet, link, "", member); w.Code != http.StatusNotFound {
		t.Fatalf("removed file still available: %d", w.Code)
	}
	if w := upload(metadata, map[string][]byte{"scanned.pdf": projectBackgroundPDFFixture("")}, admin); w.Code != 200 {
		t.Fatalf("image-only PDF upload: %d %s", w.Code, w.Body)
	}
	if w := requestProject(http.MethodPost, check, draft, member); w.Code != http.StatusBadGateway ||
		!strings.Contains(w.Body.String(), "没有可读取的正文") {
		t.Fatalf("unreadable PDF check: %d %s", w.Code, w.Body)
	}
}

func projectBackgroundPDFFixture(content string) []byte {
	stream := fmt.Sprintf("BT /F1 12 Tf 36 72 Td (%s) Tj ET", content)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 256 256] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for index, object := range objects {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return pdf.Bytes()
}
