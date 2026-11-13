package storage

import (
	"path/filepath"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestListDefs_CRUDOrderAndCache(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateListDef(model.ListDef{Name: "A", AppToken: "app1", TableID: "tbl1"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateListDef(model.ListDef{Name: "B", AppToken: "app1", TableID: "tbl2"})
	if a.ID == "" || a.ID == b.ID || b.Order <= a.Order {
		t.Fatalf("ID/order 不对: %+v %+v", a, b)
	}
	if err := s.ReorderListDefs([]string{b.ID}); err != nil {
		t.Fatal(err)
	}
	got := s.ListListDefs()
	if len(got) != 2 || got[0].ID != b.ID || got[1].ID != a.ID {
		t.Fatalf("排序不对: %v %v", got[0].Name, got[1].Name)
	}

	now := time.Now()
	recs := []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"标题": "x"}}}
	if err := s.SaveListData(a.ID, []model.ListField{{Name: "标题", Type: 1}}, recs, now); err != nil {
		t.Fatal(err)
	}
	recs[0].Fields["标题"] = "被改"
	if err := s.SaveListError(a.ID, "boom", now); err != nil {
		t.Fatal(err)
	}
	c := s.GetListCache(a.ID)
	if len(c.Records) != 1 || c.Records[0].Fields["标题"] != "x" || c.LastError != "boom" || c.LastSyncedAt.IsZero() {
		t.Fatalf("缓存不对: %+v", c)
	}

	// 重新加载持久化
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.ListListDefs()) != 2 || len(s2.GetListCache(a.ID).Records) != 1 {
		t.Fatal("未持久化")
	}

	// 改数据表 → 清缓存；只改名 → 保留
	if _, err := s.UpdateListDef(a.ID, func(d *model.ListDef) { d.Name = "A2" }); err != nil {
		t.Fatal(err)
	}
	if len(s.GetListCache(a.ID).Records) != 1 {
		t.Fatal("只改名不应清缓存")
	}
	if _, err := s.UpdateListDef(a.ID, func(d *model.ListDef) { d.TableID = "tbl9" }); err != nil {
		t.Fatal(err)
	}
	if len(s.GetListCache(a.ID).Records) != 0 {
		t.Fatal("换表应清缓存")
	}

	_ = s.SaveListData(b.ID, nil, recs, now)
	if err := s.DeleteListDef(b.ID); err != nil {
		t.Fatal(err)
	}
	if s.GetListDef(b.ID) != nil || len(s.GetListCache(b.ID).Records) != 0 {
		t.Fatal("删除未清缓存")
	}
	if err := s.SaveListData(b.ID, nil, recs, now); err != ErrListNotFound {
		t.Fatalf("已删除清单不应写缓存: %v", err)
	}
	if err := s.DeleteListDef(b.ID); err != ErrListNotFound {
		t.Fatal("重复删除应报不存在")
	}
}

func TestListWritesRollBackOnDiskError(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateListDef(model.ListDef{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateListDef(model.ListDef{Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	fields := []model.ListField{{Name: "标题", Type: 1}}
	rows := []model.ListRecord{{RecordID: "rec_a", Fields: map[string]string{"标题": "original"}}}
	if err := s.SaveListData(a.ID, fields, rows, now); err != nil {
		t.Fatal(err)
	}
	s.filePath = filepath.Join(t.TempDir(), "missing", "store.json")
	for _, write := range []func() error{
		func() error { return s.ReorderListDefs([]string{b.ID, a.ID}) },
		func() error { return s.SaveListData(a.ID, nil, nil, now) },
		func() error { return s.UpdateCachedListRecord(a.ID, "rec_a", map[string]string{"标题": "changed"}) },
		func() error { return s.UpsertListRecord(a.ID, model.ListRecord{RecordID: "rec_b"}) },
		func() error { return s.SaveListError(a.ID, "simulated", now) },
		func() error { return s.DeleteListDef(a.ID) },
	} {
		if err := write(); err == nil {
			t.Fatal("expected write failure")
		}
	}
	defs, cache := s.ListListDefs(), s.GetListCache(a.ID)
	if len(defs) != 2 || defs[0].ID != a.ID || len(cache.Fields) != 1 || len(cache.Records) != 1 ||
		cache.Records[0].Fields["标题"] != "original" || cache.LastError != "" {
		t.Fatalf("failed writes changed cache or order: %+v, %+v", defs, cache)
	}
}
