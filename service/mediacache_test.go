package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneMediaCache(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, size int, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write("expired", 10, 31*24*time.Hour)
	write("old", 100, 3*time.Hour)
	write("mid", 100, 2*time.Hour)
	write("new", 100, time.Hour)
	write(".tmp-writing", 1000, 40*24*time.Hour)

	n, err := pruneMediaCache(dir, 250, 30*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("删除数 = %d, want 2（过期 1 + 超限最久未访问 1）", n)
	}
	for name, keep := range map[string]bool{"expired": false, "old": false, "mid": true, "new": true, ".tmp-writing": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != keep {
			t.Errorf("%s 保留=%v, 期望 %v", name, err == nil, keep)
		}
	}
	// 目录不存在不报错
	if n, err := pruneMediaCache(filepath.Join(dir, "none"), 1, time.Hour, now); err != nil || n != 0 {
		t.Errorf("不存在的目录: %d %v", n, err)
	}
}

func TestResourceContentType(t *testing.T) {
	pdf := []byte("%PDF-1.7\n...")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	html := []byte("<html><script>alert(1)</script></html>")
	cases := []struct {
		typ  string
		data []byte
		want string
	}{
		{"file", pdf, "application/pdf"},
		{"image", pdf, "application/octet-stream"},
		{"file", png, "image/png"},
		{"image", png, "image/png"},
		{"file", html, "application/octet-stream"},
		{"image", html, "application/octet-stream"},
	}
	for _, c := range cases {
		if got := resourceContentType(c.typ, c.data); got != c.want {
			t.Errorf("%s %q → %s, want %s", c.typ, c.data[:4], got, c.want)
		}
	}
}
