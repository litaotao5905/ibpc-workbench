package storage

import "ibpc-workbench/knowledge"

func (d knowledgeDocument) match(q knowledge.TextMatcher, fields map[string]string) (int, bool) {
	for name, value := range fields {
		if actual, ok := d.chunk.Fields[name]; !ok || actual != value {
			return 0, false
		}
	}
	return q.MatchPrepared(d.text...)
}
