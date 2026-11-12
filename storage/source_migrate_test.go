package storage

import (
	"os"
	"path/filepath"
	"testing"
)

// 旧会话只有 source_list_id / source_record_id：加载后迁移进 source_items
func TestLoad_MigratesLegacySource(t *testing.T) {
	dir := t.TempDir()
	raw := `{"tasks":{},"conversations":{"c1":{"id":"c1","title":"旧","source_list_id":"l1","source_record_id":"r1"}},"messages":{}}`
	if err := os.WriteFile(filepath.Join(dir, "workbench_store.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := s.GetConversationByID("c1")
	if c == nil || c.SourceListID != "" || len(c.SourceItems) != 1 || c.SourceItems[0].ListID != "l1" || c.SourceItems[0].RecordID != "r1" {
		t.Fatalf("迁移不对: %+v", c)
	}
}
