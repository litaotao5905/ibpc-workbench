package feishu

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSendThreadAttachment_ImageAndFile(t *testing.T) {
	var tenantCalls int32
	var mu sync.Mutex
	var replies []map[string]any
	var fileType string
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Errorf("image upload content-type = %q", r.Header.Get("Content-Type"))
		}
		_ = r.ParseMultipartForm(1 << 20)
		if r.FormValue("image_type") != "message" {
			t.Errorf("image_type = %q", r.FormValue("image_type"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"image_key": "img_v3_abc"}})
	})
	mux.HandleFunc("/open-apis/im/v1/files", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		mu.Lock()
		fileType = r.FormValue("file_type") + "|" + r.FormValue("file_name")
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"file_key": "file_v3_xyz"}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_root/reply", func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		mu.Lock()
		replies = append(replies, body)
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_reply"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	id, key, isImg, err := s.SendThreadAttachment("om_root", "shot.PNG", []byte("png"))
	if err != nil || id != "om_reply" || key != "img_v3_abc" || !isImg {
		t.Fatalf("image: id=%q key=%q img=%v err=%v", id, key, isImg, err)
	}
	id, key, isImg, err = s.SendThreadAttachment("om_root", "需求.docx", []byte("doc"))
	if err != nil || key != "file_v3_xyz" || isImg {
		t.Fatalf("file: key=%q img=%v err=%v", key, isImg, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if fileType != "doc|需求.docx" {
		t.Errorf("file upload fields = %q", fileType)
	}
	if len(replies) != 2 || replies[0]["msg_type"] != "image" || replies[1]["msg_type"] != "file" {
		t.Fatalf("replies = %v", replies)
	}
	for _, r := range replies {
		if v, _ := r["reply_in_thread"].(bool); !v {
			t.Errorf("missing reply_in_thread: %v", r)
		}
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Fatalf("must use user token, tenant calls=%d", n)
	}
	if md := AttachmentMarkdown(true, "om_reply", "img_v3_abc", "x"); !strings.Contains(md, "feishu-res://image/om_reply/img_v3_abc") {
		t.Errorf("markdown = %q", md)
	}
}

func TestSendThreadAttachment_Limits(t *testing.T) {
	cfg := newTestConfig("http://127.0.0.1:1")
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	if _, _, _, err := s.SendThreadAttachment("om_root", "a.png", make([]byte, MaxUploadImageBytes+1)); err == nil || !strings.Contains(err.Error(), "10MB") {
		t.Errorf("image limit err = %v", err)
	}
	if _, _, _, err := s.SendThreadAttachment("om_root", "a.zip", make([]byte, MaxUploadFileBytes+1)); err == nil || !strings.Contains(err.Error(), "30MB") {
		t.Errorf("file limit err = %v", err)
	}
	if _, _, _, err := s.SendThreadAttachment("om_root", "a.zip", nil); err == nil {
		t.Errorf("empty must fail")
	}
}
