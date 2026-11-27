package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenProjectStorePreservesInvalidFile(t *testing.T) {
	for _, input := range []string{`[{"id":"important"},`, "not json", "null", "{}"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "projects.json")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if store, err := OpenProjectStore(dir); err == nil || store != nil {
			t.Fatalf("opened invalid file: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, []byte(input)) {
			t.Fatalf("file changed: %q, %v", got, err)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "projects.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProjectStore(dir); err == nil {
		t.Fatal("ignored read error")
	}
}

func TestOpenProjectStorePreservesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	if err := os.Symlink("missing", path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := OpenProjectStore(dir); err == nil {
		t.Fatal("opened dangling symlink")
	}
	if target, err := os.Readlink(path); err != nil || target != "missing" {
		t.Fatalf("symlink replaced: %q, %v", target, err)
	}
}
