package storage

import (
	"container/list"
	"maps"
	"slices"
	"sync"

	"ibpc-workbench/knowledge"
)

// KnowledgeIndex holds derived text in process memory. Bounded source
// partitions prevent idle viewers from accumulating a second permanent store.
type KnowledgeIndex struct {
	mu         sync.Mutex
	partitions map[knowledge.Source]*list.Element
	recent     list.List
}

const maxKnowledgePartitions = 64

type knowledgePartition struct {
	acl         knowledge.ACL
	grant       string
	binding     string
	fieldDigest string
	state       knowledge.SyncState
	records     map[string]knowledgeDocument
	orderedIDs  []string
}

type knowledgeDocument struct {
	chunk knowledge.Chunk
	text  []string
}

var (
	_ knowledge.Index       = (*KnowledgeIndex)(nil)
	_ knowledge.ScopedIndex = (*KnowledgeIndex)(nil)
)

func NewKnowledgeIndex() *KnowledgeIndex {
	return &KnowledgeIndex{partitions: make(map[knowledge.Source]*list.Element)}
}

func (i *KnowledgeIndex) ApplyAndSearch(snapshot knowledge.Snapshot, query knowledge.Query) ([]knowledge.Chunk, error) {
	i.mu.Lock()
	partition := i.update(snapshot)
	// Updates replace the map and ID slice rather than mutate their contents.
	records, ids, revision := partition.records, partition.orderedIDs, partition.state.Version.Revision
	i.mu.Unlock()
	if query.Limit <= 0 {
		return nil, nil
	}
	textQuery := knowledge.NewTextMatcher(query.Text)
	type match struct {
		id    string
		score int
	}
	matches := make([]match, 0, min(query.Limit, len(ids)))
	for _, id := range ids {
		score, ok := records[id].match(textQuery, query.Fields)
		if ok {
			matches = append(matches, match{id, score})
			if !textQuery.HasChinese() && len(matches) == query.Limit {
				break
			}
		}
	}
	if textQuery.HasChinese() {
		slices.SortStableFunc(matches, func(a, b match) int { return b.score - a.score })
	}
	hits := make([]knowledge.Chunk, 0, min(query.Limit, len(matches)))
	for _, matched := range matches[:min(query.Limit, len(matches))] {
		chunk := records[matched.id].chunk
		chunk.Version.Revision = revision
		chunk.Fields = maps.Clone(chunk.Fields)
		hits = append(hits, chunk)
	}
	return hits, nil
}

func (i *KnowledgeIndex) update(snapshot knowledge.Snapshot) *knowledgePartition {
	source := snapshot.State.Source
	element := i.partitions[source]
	if element == nil {
		element = i.recent.PushFront(&knowledgePartition{})
		i.partitions[source] = element
		if i.recent.Len() > maxKnowledgePartitions {
			last := i.recent.Back()
			delete(i.partitions, last.Value.(*knowledgePartition).state.Source)
			i.recent.Remove(last)
		}
	}
	i.recent.MoveToFront(element)
	partition := element.Value.(*knowledgePartition)
	sameACL := partition.acl.Proof == snapshot.ACL.Proof && partition.fieldDigest == snapshot.FieldDigest &&
		partition.grant == snapshot.Grant && partition.binding == snapshot.Binding
	if !sameACL || partition.state.Version != snapshot.State.Version || partition.state.Coverage != snapshot.State.Coverage {
		next := make(map[string]knowledgeDocument, len(snapshot.Chunks))
		ids := make([]string, 0, len(snapshot.Chunks))
		for _, chunk := range snapshot.Chunks {
			document, exists := partition.records[chunk.RecordID]
			if !sameACL || !exists || document.chunk.Version.Digest != chunk.Version.Digest {
				chunk.Fields = maps.Clone(chunk.Fields)
				document = knowledgeDocument{chunk: chunk, text: make([]string, 0, len(chunk.Fields))}
				for _, value := range chunk.Fields {
					document.text = append(document.text, knowledge.PrepareSearchText(value))
				}
			}
			next[chunk.RecordID] = document
			ids = append(ids, chunk.RecordID)
		}
		slices.Sort(ids)
		partition.records, partition.orderedIDs = next, ids
	}
	partition.acl, partition.fieldDigest, partition.state = snapshot.ACL, snapshot.FieldDigest, snapshot.State
	partition.grant, partition.binding = snapshot.Grant, snapshot.Binding
	return partition
}

// Reconcile evicts data for removed or rebound sources and outdated workbench grants.
func (i *KnowledgeIndex) Reconcile(projectID, openID, grant string, current []knowledge.SourceRef) {
	i.ReconcileScope(projectID, openID, grant, knowledge.Scope{}, knowledge.CandidateCatalog{Sources: current})
}

func (i *KnowledgeIndex) ReconcileScope(projectID, openID, grant string, scope knowledge.Scope, catalog knowledge.CandidateCatalog) {
	bindings := make(map[knowledge.Source]string, len(catalog.Sources))
	for _, ref := range catalog.Sources {
		bindings[ref.Source] = ref.Binding
	}
	i.prune(projectID, openID, func(p *knowledgePartition) bool {
		if p.grant != grant {
			return false
		}
		if binding, found := bindings[p.state.Source]; found {
			return p.binding == binding
		}
		return catalog.Limited || !scope.Includes(p.state.Source)
	})
}

func (i *KnowledgeIndex) InvalidateSource(source knowledge.Source) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if element := i.partitions[source]; element != nil {
		delete(i.partitions, source)
		i.recent.Remove(element)
	}
}

func (i *KnowledgeIndex) Invalidate(projectID, openID string) {
	i.prune(projectID, openID, func(*knowledgePartition) bool { return false })
}

func (i *KnowledgeIndex) prune(projectID, openID string, keep func(*knowledgePartition) bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for source, element := range i.partitions {
		if source.ProjectID == projectID && source.OpenID == openID && !keep(element.Value.(*knowledgePartition)) {
			delete(i.partitions, source)
			i.recent.Remove(element)
		}
	}
}
