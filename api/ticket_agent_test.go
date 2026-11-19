package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func TestTicketAgentHTTPDraftRoutes(t *testing.T) {
	h, _, cleanup := setupTestServer(t)
	defer cleanup()
	store, err := storage.NewStore(h.cfg.Snapshot().Server.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	def, err := store.CreateListDef(model.ListDef{Name: "问题单", AppToken: "app_ticket_http", TableID: "tbl_ticket", Editable: true})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{{Name: "标题", Type: 1, Primary: true}, {Name: "系统字段", Type: 1, ReadOnly: true}}
	if err := store.SaveListData(def.ID, fields, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.svc = service.NewWorkbenchService(h.cfg, store)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	path := "/api/lists/" + def.ID + "/ticket-agent"
	post := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	const firstTurn = "84e65a38-cb22-4924-b07f-e37e90dda135"
	initialPayload := `{"client_turn_id":"` + firstTurn + `","draft_revision":0,"current_fields":{"标题":"用户手填"}}`
	w := post(initialPayload)
	initial := decodeTicketHTTP(t, w, http.StatusOK)
	if initial.DraftID == "" || initial.DraftRevision != 1 || initial.TurnStatus != service.TicketTurnApplied || !initial.ReadyToSubmit || !initial.Fields["标题"].Confirmed {
		t.Fatalf("create response = %+v", initial)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("draft cache policy = %q", got)
	}
	replay := decodeTicketHTTP(t, post(initialPayload), http.StatusOK)
	if replay.ClientTurnID != firstTurn || replay.DraftID != initial.DraftID || replay.DraftRevision != initial.DraftRevision {
		t.Fatalf("first POST replay = %+v", replay)
	}
	req := httptest.NewRequest(http.MethodGet, path+"?client_turn_id="+firstTurn, nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if recovered := decodeTicketHTTP(t, w, http.StatusOK); recovered.DraftID != initial.DraftID || recovered.TurnRevision != 1 {
		t.Fatalf("first GET recovery = %+v", recovered)
	}
	edit := `{"draft_id":"` + initial.DraftID + `","draft_revision":1,"current_fields":{"标题":"新手填"}}`
	updated := decodeTicketHTTP(t, post(edit), http.StatusOK)
	conflict := decodeTicketHTTP(t, post(edit), http.StatusConflict)
	if conflict.DraftRevision != updated.DraftRevision || conflict.Fields["标题"].Value != "新手填" || len(conflict.FieldChanges) != 0 {
		t.Fatalf("conflict = %+v", conflict)
	}

	req = httptest.NewRequest(http.MethodGet, path+"?draft_id="+initial.DraftID, nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	resumed := decodeTicketHTTP(t, w, http.StatusOK)
	if resumed.DraftRevision != updated.DraftRevision || resumed.Fields["标题"].Value != "新手填" {
		t.Fatalf("get = %+v", resumed)
	}
	for _, bad := range []struct {
		body string
		code int
	}{
		{`{"list_id":"different","draft_revision":0}`, http.StatusBadRequest},
		{`{"draft_revision":0,"current_fields":{"系统字段":"no"}}`, http.StatusForbidden},
		{`{}{}`, http.StatusBadRequest},
		{`null`, http.StatusBadRequest},
	} {
		if w := post(bad.body); w.Code != bad.code {
			t.Errorf("POST %s = %d %s, want %d", bad.body, w.Code, w.Body.String(), bad.code)
		}
	}

	const attachmentTurn = "84e65a38-cb22-4924-b07f-e37e90dda136"
	postAttachment := func(data string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mp := multipart.NewWriter(&body)
		if err := mp.WriteField("payload", `{"client_turn_id":"`+attachmentTurn+`","draft_revision":0}`); err != nil {
			t.Fatal(err)
		}
		file, err := mp.CreateFormFile("attachments", "failure.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err := mp.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", mp.FormDataContentType())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	attached := decodeTicketHTTP(t, postAttachment("文件内容"), http.StatusOK)
	if attached.DraftID == "" || attached.TurnStatus != service.TicketTurnRetryable ||
		len(attached.Warnings) != 1 || attached.Warnings[0].Code != "agent_unavailable" {
		t.Fatalf("multipart without Pi = %+v", attached)
	}
	again := decodeTicketHTTP(t, postAttachment("文件内容"), http.StatusOK)
	if again.DraftID != attached.DraftID || again.DraftRevision != attached.DraftRevision || again.TurnStatus != attached.TurnStatus {
		t.Fatalf("multipart replay = %+v", again)
	}
	if w := postAttachment("另一份文件"); w.Code != http.StatusConflict {
		t.Fatalf("attachment content changed on replay = %d %s", w.Code, w.Body.String())
	}

	h.assumeUser = nil
	if w := post(`{}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous edit = %d %s", w.Code, w.Body.String())
	}
}

func decodeTicketHTTP(t *testing.T, w *httptest.ResponseRecorder, want int) service.TicketAgentResponse {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d: %s", w.Code, want, w.Body.String())
	}
	var body struct {
		Data service.TicketAgentResponse `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}
