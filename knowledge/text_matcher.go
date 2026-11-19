package knowledge

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TextMatcher scores lexical relevance. Its zero value matches all text.
type TextMatcher struct {
	words []string
	mixed bool
	han   hanTerms
	focus hanTerms
}

type hanTerms struct {
	phrases  []string
	trigrams []string
	bigrams  []string
}

var searchAliases = strings.NewReplacer(
	"范本", "模板", "样板", "模板", "样表", "模板",
	"指引", "指南", "手册", "指南",
	"查阅", "查看", "浏览", "查看",
	"设定", "配置", "设置", "配置",
	"登陆", "登录",
)

var conversationalPhrases = strings.NewReplacer(
	"相关问题", " ", "需要提单", " ", "请先", " ", "帮我", " ", "协助", " ",
	"梳理字段", " ", "请问", " ", "以及", " ", "只读查询", " ",
	"包含哪些内容", " ", "包括哪些内容", " ", "有哪些内容", " ",
	"都包含什么", " ", "包含哪些", " ", "包括哪些", " ", "有哪些", " ", "是什么", " ",
)

var referencePhrases = []string{"里提到的", "中提到的", "里说的", "中列出的", "里的", "中的"}

// PrepareSearchText folds case and common workbench aliases for reuse by indexes.
func PrepareSearchText(text string) string {
	return searchAliases.Replace(strings.ToLower(text))
}

// NewTextMatcher compiles the query once. Mixed queries retain their Latin
// terms, such as product codes, while Chinese uses weighted phrase fragments.
func NewTextMatcher(text string) TextMatcher {
	text = PrepareSearchText(strings.TrimSpace(text))
	if !strings.ContainsFunc(text, isHan) {
		return TextMatcher{words: strings.Fields(text)}
	}
	matcher := TextMatcher{mixed: true}
	for _, token := range strings.FieldsFunc(text, mixedWordBoundary) {
		token = strings.Trim(token, ".-_+")
		if strings.ContainsFunc(token, unicode.IsLetter) || strings.ContainsFunc(token, unicode.IsNumber) {
			matcher.words = append(matcher.words, token)
		}
	}
	hanCount := 0
	for _, r := range text {
		if isHan(r) {
			hanCount++
		}
	}
	original := text
	if hanCount > 10 {
		text = conversationalPhrases.Replace(text)
	}
	for _, marker := range referencePhrases {
		if before, after, ok := strings.Cut(text, marker); ok {
			after = strings.TrimSpace(after)
			matcher.focus = compileHanTerms(after, false)
			text = before + " " + after
			break
		}
	}
	matcher.han = compileHanTerms(text, hanCount == 1)
	if !matcher.HasChinese() && len(matcher.words) == 0 {
		// A non-empty question reduced to scaffolding must not match everything.
		return TextMatcher{words: []string{original}}
	}
	return matcher
}

func compileHanTerms(text string, allowSingle bool) hanTerms {
	var terms hanTerms
	seenPhrases, seenGrams := make(map[string]bool), make(map[string]bool)
	for _, phrase := range strings.FieldsFunc(text, func(r rune) bool { return !isHan(r) }) {
		runes := []rune(phrase)
		if len(runes) == 1 && !allowSingle {
			continue
		}
		if !seenPhrases[phrase] {
			terms.phrases = append(terms.phrases, phrase)
			seenPhrases[phrase] = true
		}
		for i := 0; i+2 <= len(runes); i++ {
			bigram := string(runes[i : i+2])
			if !seenGrams[bigram] {
				terms.bigrams = append(terms.bigrams, bigram)
				seenGrams[bigram] = true
			}
			if i+3 <= len(runes) {
				trigram := string(runes[i : i+3])
				if !seenGrams[trigram] {
					terms.trigrams = append(terms.trigrams, trigram)
					seenGrams[trigram] = true
				}
			}
		}
	}
	return terms
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

func mixedWordBoundary(r rune) bool {
	return isHan(r) || !(unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("._-+#", r))
}

func containsMixedWord(field, word string) bool {
	if !strings.Contains(field, word) {
		return false
	}
	return slices.ContainsFunc(strings.FieldsFunc(field, mixedWordBoundary), func(token string) bool {
		return strings.Trim(token, ".-_+") == word
	})
}

// HasChinese reports whether Chinese phrase relevance can affect ranking.
func (m TextMatcher) HasChinese() bool { return len(m.han.phrases) != 0 }

// Match scores one unprepared text. The boolean distinguishes a match from an
// unrelated document, including when the score is zero for an empty query.
func (m TextMatcher) Match(text string) (score int, matched bool) {
	return m.MatchPrepared(PrepareSearchText(text))
}

// MatchPrepared scores fields normalized by PrepareSearchText. Each fragment
// must occur within a field, so joining fields cannot invent new phrases.
func (m TextMatcher) MatchPrepared(fields ...string) (score int, matched bool) {
	contains := func(fragment string) bool {
		return slices.ContainsFunc(fields, func(field string) bool { return strings.Contains(field, fragment) })
	}
	containsWord := contains
	if m.mixed {
		containsWord = func(word string) bool {
			return slices.ContainsFunc(fields, func(field string) bool { return containsMixedWord(field, word) })
		}
	}
	for _, word := range m.words {
		if !containsWord(word) {
			return 0, false
		}
	}
	if !m.HasChinese() {
		return 0, true
	}
	if len(m.focus.phrases) > 0 {
		focusScore, ok := m.focus.score(contains)
		if !ok {
			return 0, false
		}
		score = focusScore
	}
	hanScore, ok := m.han.score(contains)
	return score + hanScore, ok
}

func (h hanTerms) score(contains func(string) bool) (int, bool) {
	score := 0
	for _, phrase := range h.phrases {
		if contains(phrase) {
			score += utf8.RuneCountInString(phrase) * 4
		}
	}
	for _, gram := range h.trigrams {
		if contains(gram) {
			score += 2
		}
	}
	pairs := 0
	for _, gram := range h.bigrams {
		if contains(gram) {
			pairs++
		}
	}
	// Require phrase/trigram hits or meaningful bigram coverage so common pairs
	// like "标准模板" in an unrelated long question do not false-positive.
	return score + pairs, score > 0 || (pairs >= 2 && pairs*3 >= len(h.bigrams))
}
