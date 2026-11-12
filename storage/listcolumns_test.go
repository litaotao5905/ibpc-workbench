package storage

import "testing"

func TestListColumnsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cols, set := s.GetListColumns(); set || len(cols) != 0 {
		t.Fatalf("未配置时应为空且 configured=false，得到 %v %v", cols, set)
	}
	if err := s.SaveListColumns([]string{"开发项描述", "实现端"}); err != nil {
		t.Fatal(err)
	}
	cols, set := s.GetListColumns()
	if !set || len(cols) != 2 || cols[0] != "开发项描述" || cols[1] != "实现端" {
		t.Fatalf("读回不一致: %v %v", cols, set)
	}
	// 重新加载后仍在
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cols2, set2 := s2.GetListColumns(); !set2 || len(cols2) != 2 {
		t.Fatalf("重载后丢失: %v %v", cols2, set2)
	}
}
