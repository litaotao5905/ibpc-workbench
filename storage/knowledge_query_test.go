package storage

import (
	"testing"

	"ibpc-workbench/knowledge"
)

func TestKnowledgeChineseNaturalQueryRankingAndFilters(t *testing.T) {
	source := knowledge.Source{ProjectID: "p", OpenID: "u", SourceID: "list", Type: knowledge.SourceList}
	snapshot := knowledge.Snapshot{
		ACL:   knowledge.ACL{Source: source, Proof: "user"},
		State: knowledge.SyncState{Source: source, Version: knowledge.Version{Digest: "version"}},
	}
	for _, row := range []struct{ id, title, status string }{
		{"a-unrelated", "清单列表显示异常", "open"},
		{"b-fragment", "入口文字大小", "open"},
		{"c-feedback", "增加工作台反馈入口", "open"},
		{"d-config", "开发机配置无法保存", "closed"},
		{"e-mixed", "HR2.0 反馈入口", "open"},
		{"f-reordered", "发送邮件后失败", "open"},
	} {
		snapshot.Chunks = append(snapshot.Chunks, knowledge.Chunk{
			Evidence: knowledge.Evidence{Source: source, RecordID: row.id, Version: knowledge.Version{Digest: row.id}},
			Fields:   map[string]string{"title": row.title, "status": row.status},
		})
	}
	index := NewKnowledgeIndex()
	for _, tc := range []struct {
		name, text, status, first string
		count                     int
	}{
		{"acceptance question with status", "工作台反馈入口和开发机配置相关问题需要提单，请先协助梳理字段", "open", "c-feedback", 2},
		{"exact feedback", "反馈入口", "", "c-feedback", 2},
		{"only weak fragment", "入口权限", "", "", 0},
		{"reordered concept", "邮件发送失败", "", "f-reordered", 1},
		{"ASCII version with Chinese", "HR2.0反馈入口", "", "e-mixed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := knowledge.Query{Text: tc.text, Limit: 10}
			if tc.status != "" {
				query.Fields = map[string]string{"status": tc.status}
			}
			hits, err := index.ApplyAndSearch(snapshot, query)
			if err != nil || len(hits) != tc.count || (tc.count > 0 && hits[0].RecordID != tc.first) {
				t.Fatalf("search for %q: %+v, %v", tc.text, hits, err)
			}
		})
	}
}
