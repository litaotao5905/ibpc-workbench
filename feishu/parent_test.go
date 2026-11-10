package feishu

import "testing"

func TestMapRecordToTask_ParentRecord(t *testing.T) {
	b := newBitableTestService("http://unused")
	m := b.cfg.Bitable.FieldMapping
	if m.Parent == "" {
		m.Parent = "父记录"
	}
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"none", nil, ""},
		{"empty array", []any{}, ""},
		{"lark-cli id objects", []any{map[string]any{"id": "recP"}}, "recP"},
		{"search api record_ids", []any{map[string]any{"record_ids": []any{"recP"}, "text": "父", "table_id": "tblX"}}, "recP"},
		{"list api link_record_ids", map[string]any{"link_record_ids": []any{"recP", "recQ"}}, "recP"},
		{"plain strings", []any{"recP"}, "recP"},
		{"self reference ignored", []any{map[string]any{"id": "r1"}}, ""},
	}
	for _, tc := range cases {
		fields := map[string]interface{}{"序号": "68"}
		if tc.value != nil {
			fields["父记录"] = tc.value
		}
		task := b.mapRecordToTask(bitableRecordItem{RecordID: "r1", Fields: fields}, m)
		if task.ParentRecordID != tc.want {
			t.Errorf("%s: ParentRecordID = %q, want %q", tc.name, task.ParentRecordID, tc.want)
		}
		if task.Code != "DEV-068" {
			t.Errorf("%s: Code = %q, want DEV-068", tc.name, task.Code)
		}
	}
}
