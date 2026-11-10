package feishu

import "testing"

func TestMapRecordToTask_SortAndSeq(t *testing.T) {
	b := newBitableTestService("http://unused")
	m := b.cfg.Bitable.FieldMapping
	for _, tc := range []struct {
		sortVal any
		want    float64
	}{{float64(30), 30}, {"25.5", 25.5}, {nil, 0}, {"", 0}} {
		fields := map[string]interface{}{"序号": "68"}
		if tc.sortVal != nil {
			fields["排序"] = tc.sortVal
		}
		task := b.mapRecordToTask(bitableRecordItem{RecordID: "r1", Fields: fields}, m)
		if task.SortOrder != tc.want || task.SeqNo != 68 {
			t.Errorf("sort %v: SortOrder=%v SeqNo=%d", tc.sortVal, task.SortOrder, task.SeqNo)
		}
	}
}
