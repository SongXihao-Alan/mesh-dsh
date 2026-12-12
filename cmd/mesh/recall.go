package main

import (
	"slices"
	"strings"
	"unicode"
)

// Words and adjacent Chinese characters also match project names inside a sentence.
func memoryTerms(text string) map[string]bool {
	terms := make(map[string]bool)
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		latin := strings.Builder{}
		flush := func() {
			if latin.Len() > 1 {
				terms[latin.String()] = true
			}
			latin.Reset()
		}
		var previous rune
		for _, r := range word {
			if unicode.Is(unicode.Han, r) {
				flush()
				if previous != 0 {
					terms[string([]rune{previous, r})] = true
				}
				previous = r
			} else {
				previous = 0
				latin.WriteRune(r)
			}
		}
		flush()
	}
	return terms
}

// Keep recent context and use older slots for records that match the current task.
func recall(memories []event, query string) []event {
	const limit = 30
	if len(memories) <= limit {
		return memories
	}
	queryTerms := memoryTerms(query)
	split := len(memories) - limit/2
	type match struct{ index, score int }
	candidates := make([]match, split)
	for i, memory := range memories[:split] {
		score := 0
		for term := range memoryTerms(memory.Text) {
			if queryTerms[term] {
				score++
			}
		}
		candidates[i] = match{i, score}
	}
	slices.SortFunc(candidates, func(a, b match) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return b.index - a.index
	})
	chosen := candidates[:limit/2]
	slices.SortFunc(chosen, func(a, b match) int { return a.index - b.index })
	result := make([]event, 0, limit)
	for _, candidate := range chosen {
		result = append(result, memories[candidate.index])
	}
	return append(result, memories[split:]...)
}
