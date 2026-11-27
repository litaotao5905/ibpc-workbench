package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ibpc-workbench/service"
)

func TestConversationArchiveAPI(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	h.checkChatMember = func(string, string) error { return nil }

	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("list: %d %s", list.Code, list.Body.String())
	}
	var listBody struct {
		Code int `json:"code"`
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listBody); err != nil || len(listBody.Data) == 0 {
		t.Fatalf("会话列表为空: %s", list.Body.String())
	}
	convID := listBody.Data[0].ID

	put := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/conversations/"+convID+"/archive", bytes.NewBufferString(`{"archived":true}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(put, req)
	if put.Code != http.StatusOK {
		t.Fatalf("archive put: %d %s", put.Code, put.Body.String())
	}

	list2 := httptest.NewRecorder()
	mux.ServeHTTP(list2, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	var listed struct {
		Data []struct {
			ID         string `json:"id"`
			Archived   bool   `json:"archived"`
			ArchivedAt int64  `json:"archived_at"`
		} `json:"data"`
	}
	_ = json.Unmarshal(list2.Body.Bytes(), &listed)
	found := false
	for _, c := range listed.Data {
		if c.ID == convID {
			found = true
			if !c.Archived || c.ArchivedAt == 0 {
				t.Fatalf("列表未填充归档字段: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("归档后会话应从列表数据中仍返回（前端再过滤）")
	}

	post := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/conversations/"+convID+"/archive?project_id=default", bytes.NewBufferString(`{"archived":false}`))
	req2.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(post, req2)
	if post.Code != http.StatusOK {
		t.Fatalf("archive post unarchive: %d %s", post.Code, post.Body.String())
	}
}

func TestConversationArchiveRequiresChatMember(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	h.checkChatMember = func(string, string) error { return service.ErrNotChatMember }

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/conversations/conv_x/archive", bytes.NewBufferString(`{"archived":true}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Fatalf("非群成员应被拒绝: %d %s", w.Code, w.Body.String())
	}
}
