package feishu

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDriveAndPostFlow(t *testing.T) {
	var tenantCalls int32
	var mu sync.Mutex
	var posts []map[string]any
	var upFields string
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		if r.FormValue("image_type") != "message" {
			t.Errorf("image_type = %q", r.FormValue("image_type"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"image_key": "img_v3_abc"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/create_folder", func(w http.ResponseWriter, r *http.Request) {
		b := readBody(t, r)
		if b["name"] != DriveCacheFolderName {
			t.Errorf("folder name = %v", b["name"])
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"token": "fld1"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/files/upload_all", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		mu.Lock()
		upFields = r.FormValue("parent_type") + "|" + r.FormValue("parent_node") + "|" + r.FormValue("file_name") + "|" + r.FormValue("size")
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"file_token": "box1"}})
	})
	mux.HandleFunc("/open-apis/drive/v1/metas/batch_query", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"metas": []any{map[string]any{"url": "https://x.feishu.cn/file/box1"}}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/om_root/reply", func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		mu.Lock()
		posts = append(posts, body)
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_reply"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	key, err := s.UploadIMImage("shot.PNG", []byte("png"))
	if err != nil || key != "img_v3_abc" {
		t.Fatalf("image: key=%q err=%v", key, err)
	}
	fld, err := s.CreateDriveFolder(DriveCacheFolderName)
	if err != nil || fld != "fld1" {
		t.Fatalf("folder: %q %v", fld, err)
	}
	tok, err := s.UploadDriveFile(fld, "需求.docx", []byte("doc"))
	if err != nil || tok != "box1" {
		t.Fatalf("upload: %q %v", tok, err)
	}
	u, err := s.DriveFileURL(tok)
	if err != nil || !strings.HasSuffix(u, "/box1") {
		t.Fatalf("url: %q %v", u, err)
	}
	id, err := s.SendThreadPost("om_root", []PostItem{{Text: "看下"}, {ImageKey: key}, {LinkText: "需求.docx", LinkURL: u}})
	if err != nil || id != "om_reply" {
		t.Fatalf("post: %q %v", id, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if upFields != "explorer|fld1|需求.docx|3" {
		t.Errorf("upload fields = %q", upFields)
	}
	if len(posts) != 1 || posts[0]["msg_type"] != "post" || posts[0]["reply_in_thread"] != true {
		t.Fatalf("post body = %#v", posts)
	}
	c, _ := posts[0]["content"].(string)
	for _, want := range []string{`"tag":"text"`, `"image_key":"img_v3_abc"`, `"tag":"a"`, `"href":"https://x.feishu.cn/file/box1"`} {
		if !strings.Contains(c, want) {
			t.Errorf("post content missing %s: %s", want, c)
		}
	}
	if md := ImageEchoMarkdown("om_reply", "img_v3_abc"); !strings.Contains(md, "feishu-res://image/om_reply/img_v3_abc") {
		t.Errorf("echo markdown = %q", md)
	}
}

func TestUploadLimitsAndPermission(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/drive/v1/files/create_folder", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 99991679, "msg": "Unauthorized. scope required"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	if _, err := s.UploadIMImage("a.png", make([]byte, MaxUploadImageBytes+1)); err == nil || !strings.Contains(err.Error(), "10MB") {
		t.Errorf("image limit err = %v", err)
	}
	if _, err := s.UploadDriveFile("f", "a.zip", make([]byte, MaxUploadFileBytes+1)); err == nil || !strings.Contains(err.Error(), "20MB") {
		t.Errorf("file limit err = %v", err)
	}
	if _, err := s.UploadDriveFile("f", "a.zip", nil); err == nil {
		t.Error("empty file should fail")
	}
	if _, err := s.CreateDriveFolder("x"); err == nil || !strings.Contains(err.Error(), "权限") {
		t.Errorf("permission err = %v", err)
	}
	if _, err := s.SendThreadPost("om_root", nil); err == nil {
		t.Error("empty post should fail")
	}
	_ = atomic.LoadInt32(&tenantCalls)
}
