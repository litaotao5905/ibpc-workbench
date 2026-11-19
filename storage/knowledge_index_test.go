package storage

import (
	"testing"

	"ibpc-workbench/knowledge"
)

func TestKnowledgeIndexRebuildAndInvalidation(t *testing.T) {
	source := knowledge.Source{ProjectID: "p1", OpenID: "ou_a", SourceID: "list", Type: knowledge.SourceList}
	index := NewKnowledgeIndex()
	chunk := func(id, text string) knowledge.Chunk {
		return knowledge.Chunk{
			Evidence: knowledge.Evidence{Source: source, RecordID: id, Version: knowledge.Version{Digest: text}},
			Fields:   map[string]string{"title": text},
		}
	}
	snapshot := knowledge.Snapshot{
		ACL: knowledge.ACL{Source: source, Proof: "grant-1"},
		State: knowledge.SyncState{
			Source: source, Coverage: knowledge.CoverageComplete, Version: knowledge.Version{Revision: "1", Digest: "view-1"},
		},
		FieldDigest: "fields-1",
		Binding:     "binding-1",
		Grant:       "project-grant-1",
		Chunks:      []knowledge.Chunk{chunk("stable", "alpha"), chunk("gone", "beta")},
	}
	search := func() []knowledge.Chunk {
		t.Helper()
		hits, err := index.ApplyAndSearch(snapshot, knowledge.Query{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	oldHits := search()
	partition := index.partitions[source].Value.(*knowledgePartition)
	stableText := &partition.records["stable"].text[0]
	oldHits[1].Fields["title"] = "caller mutation"
	snapshot.State.Version = knowledge.Version{Revision: "2", Digest: "view-2"}
	snapshot.Chunks[1] = chunk("added", "gamma")
	hits := search()
	if len(hits) != 2 || hits[0].RecordID != "added" || hits[1].RecordID != "stable" ||
		hits[1].Fields["title"] != "alpha" || hits[1].Version.Revision != "2" ||
		&partition.records["stable"].text[0] != stableText {
		t.Fatalf("unexpected same-count update or unchanged row rebuild: %+v", hits)
	}
	search()
	if &partition.records["stable"].text[0] != stableText {
		t.Fatal("idempotent update rebuilt an unchanged row")
	}
	snapshot.FieldDigest = "fields-2"
	search()
	if &partition.records["stable"].text[0] == stableText {
		t.Fatal("column permission change reused a prior derived document")
	}
	stableText = &partition.records["stable"].text[0]
	snapshot.ACL.Proof = "grant-2"
	search()
	if &partition.records["stable"].text[0] == stableText {
		t.Fatal("access proof change reused a prior derived document")
	}
	index.Invalidate(source.ProjectID, "ou_other")
	if index.partitions[source] == nil {
		t.Fatal("invalidating another viewer cleared this viewer's index")
	}
	current := []knowledge.SourceRef{{Source: source, Binding: snapshot.Binding}}
	index.Reconcile(source.ProjectID, source.OpenID, snapshot.Grant, current)
	if index.partitions[source] == nil {
		t.Fatal("reconciling the same source evicted verified data")
	}
	index.Reconcile(source.ProjectID, source.OpenID, "project-grant-2", current)
	if index.partitions[source] != nil {
		t.Fatal("project grant change left derived data in memory")
	}
	search()
	current[0].Binding = "binding-2"
	index.Reconcile(source.ProjectID, source.OpenID, snapshot.Grant, current)
	if index.partitions[source] != nil {
		t.Fatal("source rebind left derived data in memory")
	}
	search()
	index.Reconcile(source.ProjectID, source.OpenID, snapshot.Grant, nil)
	if index.partitions[source] != nil {
		t.Fatal("source removal left derived data in memory")
	}
	search()
	index.Invalidate(source.ProjectID, source.OpenID)
	if index.partitions[source] != nil || index.recent.Len() != 0 {
		t.Fatal("invalidation left derived data in memory")
	}
}

func TestKnowledgeIndexScopedReconciliation(t *testing.T) {
	index := NewKnowledgeIndex()
	listSource := knowledge.Source{ProjectID: "p", OpenID: "u", SourceID: "same", Type: knowledge.SourceList}
	wikiSource := listSource
	wikiSource.Type = "wiki"
	for _, source := range []knowledge.Source{listSource, wikiSource} {
		_, err := index.ApplyAndSearch(knowledge.Snapshot{
			State: knowledge.SyncState{Source: source}, Grant: "grant", Binding: "binding",
		}, knowledge.Query{})
		if err != nil {
			t.Fatal(err)
		}
	}
	scope := knowledge.Scope{SourceIDs: []string{listSource.SourceID}, SourceTypes: []knowledge.SourceType{knowledge.SourceList}}
	index.ReconcileScope("p", "u", "grant", scope, knowledge.CandidateCatalog{Limited: true})
	if index.partitions[listSource] == nil || index.partitions[wikiSource] == nil {
		t.Fatal("bounded catalog treated omitted partitions as deleted")
	}
	index.ReconcileScope("p", "u", "grant", scope, knowledge.CandidateCatalog{})
	if index.partitions[listSource] != nil || index.partitions[wikiSource] == nil {
		t.Fatal("complete scoped catalog did not evict only the deleted list")
	}
	index.ReconcileScope("p", "u", "changed", scope, knowledge.CandidateCatalog{})
	if index.partitions[wikiSource] != nil {
		t.Fatal("grant change left an unrelated old partition")
	}
}
