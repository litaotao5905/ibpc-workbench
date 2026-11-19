package storage

import (
	"container/list"
	"maps"
	"slices"
	"strings"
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

var _ knowledge.Index = (*KnowledgeIndex)(nil)

func NewKnowledgeIndex() *KnowledgeIndex {
	return &KnowledgeIndex{partitions: make(map[knowledge.Source]*list.Element)}
}

func (i *KnowledgeIndex) ApplyAndSearch(snapshot knowledge.Snapshot, query knowledge.Query) ([]knowledge.Chunk, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	partition := i.update(snapshot)
	terms := strings.Fields(strings.ToLower(query.Text))
	hits := []knowledge.Chunk{}
	for _, id := range partition.orderedIDs {
		if len(hits) == query.Limit {
			break
		}
		document := partition.records[id]
		if !document.matches(terms, query.Fields) {
			continue
		}
		chunk := document.chunk
		chunk.Version.Revision = partition.state.Version.Revision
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
					document.text = append(document.text, strings.ToLower(value))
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
	bindings := make(map[knowledge.Source]string, len(current))
	for _, ref := range current {
		bindings[ref.Source] = ref.Binding
	}
	i.prune(projectID, openID, func(p *knowledgePartition) bool {
		binding, found := bindings[p.state.Source]
		return found && p.grant == grant && p.binding == binding
	})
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

func (d knowledgeDocument) matches(terms []string, fields map[string]string) bool {
	for name, value := range fields {
		if actual, ok := d.chunk.Fields[name]; !ok || actual != value {
			return false
		}
	}
	for _, term := range terms {
		if !slices.ContainsFunc(d.text, func(value string) bool { return strings.Contains(value, term) }) {
			return false
		}
	}
	return true
}
