package storage

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type knowledgeTextQuery struct {
	words    []string
	phrases  []string
	trigrams []string
	bigrams  []string
}

var conversationalPhrases = strings.NewReplacer(
	"相关问题", " ", "需要提单", " ", "请先", " ", "帮我", " ", "协助", " ",
	"梳理字段", " ", "请问", " ", "以及", " ",
)

func parseKnowledgeQuery(text string) knowledgeTextQuery {
	text = strings.ToLower(strings.TrimSpace(text))
	if !strings.ContainsFunc(text, isKnowledgeHan) {
		return knowledgeTextQuery{words: strings.Fields(text)}
	}

	var words []string
	for _, token := range strings.FieldsFunc(text, func(r rune) bool {
		return isKnowledgeHan(r) || !(unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("._-+#", r))
	}) {
		if token = strings.Trim(token, ".-_+"); strings.ContainsFunc(token, unicode.IsLetter) || strings.ContainsFunc(token, unicode.IsNumber) {
			words = append(words, token)
		}
	}
	hanCount := 0
	for _, r := range text {
		if isKnowledgeHan(r) {
			hanCount++
		}
	}
	original := text
	if hanCount > 10 {
		text = conversationalPhrases.Replace(text)
	}
	var phrases, trigrams, bigrams []string
	seenPhrases, seenGrams := make(map[string]bool), make(map[string]bool)
	for _, phrase := range strings.FieldsFunc(text, func(r rune) bool { return !isKnowledgeHan(r) }) {
		runes := []rune(phrase)
		if len(runes) == 1 && hanCount != 1 {
			continue
		}
		if !seenPhrases[phrase] {
			phrases = append(phrases, phrase)
			seenPhrases[phrase] = true
		}
		for i := 0; i+2 <= len(runes); i++ {
			bigram := string(runes[i : i+2])
			if !seenGrams[bigram] {
				bigrams = append(bigrams, bigram)
				seenGrams[bigram] = true
			}
			if i+3 <= len(runes) {
				trigram := string(runes[i : i+3])
				if !seenGrams[trigram] {
					trigrams = append(trigrams, trigram)
					seenGrams[trigram] = true
				}
			}
		}
	}
	if len(phrases) == 0 && len(words) == 0 {
		// A query made entirely of removed scaffolding must never match all rows.
		words = []string{original}
	}
	return knowledgeTextQuery{words: words, phrases: phrases, trigrams: trigrams, bigrams: bigrams}
}

func isKnowledgeHan(r rune) bool { return unicode.Is(unicode.Han, r) }

func (q knowledgeTextQuery) hasChinese() bool { return len(q.phrases) != 0 }

func (d knowledgeDocument) match(q knowledgeTextQuery, fields map[string]string) (int, bool) {
	for name, value := range fields {
		if actual, ok := d.chunk.Fields[name]; !ok || actual != value {
			return 0, false
		}
	}
	contains := func(term string) bool {
		return slices.ContainsFunc(d.text, func(value string) bool { return strings.Contains(value, term) })
	}
	for _, word := range q.words {
		if !contains(word) {
			return 0, false
		}
	}
	if !q.hasChinese() {
		return 0, true
	}

	// Contiguous terms outrank a collection of overlapping fragments.
	// A single common Han character is not evidence for a longer question.
	score := 0
	for _, phrase := range q.phrases {
		if contains(phrase) {
			score += utf8.RuneCountInString(phrase) * 4
		}
	}
	for _, gram := range q.trigrams {
		if contains(gram) {
			score += 2
		}
	}
	pairs := 0
	for _, gram := range q.bigrams {
		if contains(gram) {
			pairs++
		}
	}
	return score + pairs, score > 0 || pairs >= 2
}
