package service

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func boolPtr(v bool) *bool { return &v }

func TestListFieldEditable_PersonFields(t *testing.T) {
	cases := []struct {
		name string
		f    model.ListField
		want bool
	}{
		{"type11", model.ListField{Name: "负责人", Type: 11}, true},
		{"uiUser", model.ListField{Name: "提报人", Type: 0, UIType: "User"}, true},
		{"readonlyUser", model.ListField{Name: "创建人", Type: 11, ReadOnly: true}, false},
		{"createdBy1003", model.ListField{Name: "创建人", Type: 1003, ReadOnly: true}, false},
	}
	for _, tc := range cases {
		if got := ListFieldEditable(tc.f); got != tc.want {
			t.Errorf("%s: ListFieldEditable=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestConvertUserCellValue(t *testing.T) {
	dir := map[string]model.PersonOption{
		"ou_alice": {OpenID: "ou_alice", Name: "张三", EnName: "Alice", Email: "alice@example.com"},
		"ou_bob":   {OpenID: "ou_bob", Name: "李四", EnName: "Bob"},
		"ou_dup1":  {OpenID: "ou_dup1", Name: "重名"},
		"ou_dup2":  {OpenID: "ou_dup2", Name: "重名"},
	}
	multiField := model.BitableField{FieldName: "负责人", Type: 11, Multiple: boolPtr(true)}
	singleField := model.BitableField{FieldName: "主责人", Type: 11, Multiple: boolPtr(false)}

	t.Run("json multi select", func(t *testing.T) {
		local, remote, ids, err := convertCellValueWithDir(multiField, `[{"id":"ou_alice","name":"张三"},{"id":"ou_bob","name":"李四"}]`, dir)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if local != "张三、李四" {
			t.Fatalf("local=%v, want 张三、李四", local)
		}
		if !reflect.DeepEqual(ids, []string{"ou_alice", "ou_bob"}) {
			t.Fatalf("ids=%v, want [ou_alice ou_bob]", ids)
		}
		wantRemote := []map[string]string{{"id": "ou_alice"}, {"id": "ou_bob"}}
		if !reflect.DeepEqual(remote, wantRemote) {
			t.Fatalf("remote=%#v, want %#v", remote, wantRemote)
		}
	})

	t.Run("single user constraint", func(t *testing.T) {
		_, _, _, err := convertCellValueWithDir(singleField, `[{"id":"ou_alice"},{"id":"ou_bob"}]`, dir)
		if err == nil || !strings.Contains(err.Error(), "单选") {
			t.Fatalf("expected single-user error, got %v", err)
		}
		local, remote, ids, err := convertCellValueWithDir(singleField, `[{"id":"ou_alice"}]`, dir)
		if err != nil || local != "张三" || !reflect.DeepEqual(ids, []string{"ou_alice"}) {
			t.Fatalf("single valid failed: local=%v remote=%v ids=%v err=%v", local, remote, ids, err)
		}
	})

	t.Run("name lookup and clear", func(t *testing.T) {
		local, remote, ids, err := convertCellValueWithDir(multiField, "张三、Bob", dir)
		if err != nil || local != "张三、李四" || !reflect.DeepEqual(ids, []string{"ou_alice", "ou_bob"}) {
			t.Fatalf("name resolution failed: local=%v remote=%v ids=%v err=%v", local, remote, ids, err)
		}
		if _, _, _, err := convertCellValueWithDir(multiField, "重名", dir); err == nil || !strings.Contains(err.Error(), "同名") {
			t.Fatalf("expected duplicate name error, got %v", err)
		}
		if _, _, _, err := convertCellValueWithDir(multiField, "不存在的人", dir); err == nil {
			t.Fatalf("expected unknown user error")
		}
		local, remote, ids, err = convertCellValueWithDir(multiField, "", dir)
		if err != nil || local != "" || remote != nil || len(ids) != 0 {
			t.Fatalf("clear failed: local=%v remote=%v ids=%v err=%v", local, remote, ids, err)
		}
	})
}

func TestUpdateListRecord_PersonWriteBackAndCache(t *testing.T) {
	svc, store := newMockService(t)
	if err := store.SaveProjectMembers(map[string]model.UserProfileInfo{
		"张三": {OpenID: "ou_zhangsan_01", Name: "张三", Role: "开发"},
		"李四": {OpenID: "ou_lisi_02", Name: "李四", Role: "测试"},
	}); err != nil {
		t.Fatal(err)
	}
	svc.listFetchFn = func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error) {
		return []model.ListField{
				{Name: "标题", Type: 1},
				{Name: "负责人", Type: 11, Multiple: boolPtr(true)},
			},
			[]model.ListRecord{
				{RecordID: "rec1", Fields: map[string]string{"标题": "修 bug", "负责人": "张三"}, UserIDs: map[string][]string{"负责人": {"ou_zhangsan_01"}}},
			},
			nil
	}
	def, err := svc.CreateList(Actor{OpenID: model.SeedAdminOpenID, Name: "admin"}, ListDefInput{
		Name:     "问题",
		URL:      "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o",
		Editable: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.WaitListSync(def.ID, 5*time.Second) {
		t.Fatal("sync timeout")
	}

	var written map[string]any
	svc.listWriteFn = func(appToken, tableID, recordID string, fields map[string]any) error {
		written = fields
		return nil
	}

	rec, err := svc.UpdateListRecord(def.ID, "rec1", map[string]string{
		"负责人": `[{"id":"ou_zhangsan_01","name":"张三"},{"id":"ou_lisi_02","name":"李四"}]`,
	})
	if err != nil {
		t.Fatalf("UpdateListRecord: %v", err)
	}
	wantRemote := []map[string]string{{"id": "ou_zhangsan_01"}, {"id": "ou_lisi_02"}}
	if !reflect.DeepEqual(written["负责人"], wantRemote) {
		t.Fatalf("written=%#v, want %#v", written["负责人"], wantRemote)
	}
	if rec.Fields["负责人"] != "张三、李四" || !reflect.DeepEqual(rec.UserIDs["负责人"], []string{"ou_zhangsan_01", "ou_lisi_02"}) {
		t.Fatalf("updated record mismatch: %+v", rec)
	}

	// Clearing person field sends nil and removes cached UserIDs
	rec, err = svc.UpdateListRecord(def.ID, "rec1", map[string]string{"负责人": ""})
	if err != nil {
		t.Fatalf("clear UpdateListRecord: %v", err)
	}
	if val, exists := written["负责人"]; !exists || val != nil {
		t.Fatalf("clear payload should contain explicit nil, got %#v", written)
	}
	if rec.Fields["负责人"] != "" || len(rec.UserIDs["负责人"]) != 0 {
		t.Fatalf("cleared record mismatch: %+v", rec)
	}
}
