package memory

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// recallTerms uses adjacent ideographs for unsegmented text and whole words
// for identifiers. A punctuation boundary never produces a synthetic bigram.
func recallTerms(text string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		s := []rune(word)
		for start := 0; start < len(s); {
			han := unicode.Is(unicode.Han, s[start])
			end := start + 1
			for end < len(s) && unicode.Is(unicode.Han, s[end]) == han {
				end++
			}
			if !han || end-start == 1 {
				out = append(out, string(s[start:end]))
			} else {
				for i := start; i+1 < end; i++ {
					out = append(out, string(s[i:i+2]))
				}
			}
			start = end
		}
	}
	return out
}

func queryTerms(query string) []string {
	var terms []string
	seen := map[string]bool{}
	for _, t := range recallTerms(query) {
		switch t {
		case "的", "了", "吗", "是", "我", "要", "有", "请", "在", "和", "与", "用", "是什", "什么", "怎么", "哪个", "如何", "哪些", "多少", "是否", "需要", "请问", "可以", "应该", "我的", "我们", "the", "of", "a", "is", "and", "to", "how", "what":
			continue
		}
		if !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	return terms
}

type posting struct {
	doc int
	tf  int
}

// recallIndex contains no raw note bodies. The caller selects the authorized
// notes before computing document frequencies; hidden scopes cannot affect rank.
type recallIndex struct {
	length  []int
	terms   map[string][]posting
	average float64
}

func indexNotes(notes []Note, only map[string]bool) *recallIndex {
	index := &recallIndex{terms: make(map[string][]posting), length: make([]int, len(notes))}
	for i, n := range notes {
		add := func(text string, weight int) {
			for _, term := range recallTerms(text) {
				index.length[i]++
				if only != nil && !only[term] {
					continue
				}
				rows := index.terms[term]
				if len(rows) > 0 && rows[len(rows)-1].doc == i {
					rows[len(rows)-1].tf += weight
				} else {
					index.terms[term] = append(rows, posting{i, weight})
				}
			}
		}
		add(strings.TrimSuffix(n.Path, ".md"), 3)
		add(n.Description, 2)
		add(n.Content, 1)
		index.average += float64(index.length[i])
	}
	index.average = max(1, index.average/float64(max(1, len(notes))))
	return index
}

// BM25 with a mild length penalty so a long project note can still compete
// with a one-line fact. Break ties in input order (newest first).
func (idx *recallIndex) scores(terms []string) []float64 {
	scores := make([]float64, len(idx.length))
	for _, term := range terms {
		rows := idx.terms[term]
		idf := math.Log((float64(len(scores)) + 1) / (float64(len(rows)) + .5))
		for _, p := range rows {
			tf := float64(p.tf)
			penalty := 1.2 * (.55 + .45*float64(idx.length[p.doc])/idx.average)
			scores[p.doc] += idf * (2.2 * tf) / (tf + penalty)
		}
	}
	return scores
}

func topNotes(scores []float64, limit int) []int {
	var out []int
	for i, score := range scores {
		if score <= 0 {
			continue
		}
		at := 0
		for at < len(out) && score <= scores[out[at]] {
			at++
		}
		if at < limit {
			out = slices.Insert(out, at, i)
			if len(out) > limit {
				out = out[:limit]
			}
		}
	}
	return out
}

// Link only to a managed note with the exact name in the same scope.
// A reference is evidence of relatedness, never authority or a file path.
type noteKey struct{ scope, name string }

func noteLinks(notes []Note, scopes []string) [][]int {
	id := make(map[noteKey]int, len(notes))
	for i, n := range notes {
		id[noteKey{scopes[i], n.Path}] = i
	}
	graph := make([][]int, len(notes))
	for i, n := range notes {
		if n.ExternalInput {
			continue
		}
		text := n.Content
		for len(graph[i]) < 12 {
			_, after, ok := strings.Cut(text, "[[")
			if !ok {
				break
			}
			name, rest, ok := strings.Cut(after, "]]")
			if !ok {
				break
			}
			text = rest
			name = strings.TrimSuffix(strings.TrimSpace(name), ".md") + ".md"
			j, exists := id[noteKey{scopes[i], name}]
			if !exists || i == j || notes[j].ExternalInput || len(graph[j]) >= 12 || slices.Contains(graph[i], j) {
				continue
			}
			graph[i] = append(graph[i], j)
			graph[j] = append(graph[j], i)
		}
	}
	return graph
}

func expandLinks(raw []float64, graph [][]int) []float64 {
	scores := slices.Clone(raw)
	for i, neighbors := range graph {
		for _, j := range neighbors {
			scores[j] += .25 * raw[i]
		}
	}
	return scores
}

// RecallHit identifies a candidate, not a verified answer.
type RecallHit struct {
	Index   int
	Snippet string
}

// rerankLinks changes the order, never membership, of the best direct
// matches. A popular cross-reference must not displace the only evidence
// for one part of a question.
func rerankLinks(raw []float64, graph [][]int, limit int) []int {
	rows := topNotes(raw, limit)
	scores := expandLinks(raw, graph)
	slices.SortStableFunc(rows, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	return rows
}

// SearchNotes ranks a fresh, already authorized snapshot. Scopes are opaque
// per-root identities, not agent display names. No text or grants are cached
// across calls. Equal scores retain the supplied order.
func SearchNotes(notes []Note, scopes []string, query string, limit int) []RecallHit {
	terms := queryTerms(query)
	if len(terms) == 0 || limit < 1 || len(notes) == 0 || len(notes) != len(scopes) {
		return nil
	}
	var rows []int
	// A single Han character has no bigram.
	if runes := []rune(strings.TrimSpace(query)); len(runes) == 1 && unicode.Is(unicode.Han, runes[0]) {
		for i, n := range notes {
			if strings.Contains(n.Path+n.Description+n.Content, string(runes)) {
				rows = append(rows, i)
				if len(rows) >= limit {
					break
				}
			}
		}
	} else {
		only := make(map[string]bool, len(terms))
		for _, term := range terms {
			only[term] = true
		}
		raw := indexNotes(notes, only).scores(terms)
		rows = rerankLinks(raw, noteLinks(notes, scopes), limit)
	}
	hits := make([]RecallHit, 0, len(rows))
	for _, i := range rows {
		hits = append(hits, RecallHit{Index: i, Snippet: recallSnippet(notes[i].Content, terms)})
	}
	return hits
}

// Keep the strongest local evidence rather than always quoting the beginning.
func recallSnippet(body string, terms []string) string {
	const size = 180
	body = strings.Join(strings.Fields(body), " ")
	if utf8.RuneCountInString(body) <= size {
		return body
	}
	chars := []rune(body)
	start, best := 0, 0
	for i := 0; i < len(chars); i += size / 2 {
		window := strings.ToLower(string(chars[i:min(i+size, len(chars))]))
		matched := 0
		for _, term := range terms {
			if strings.Contains(window, term) {
				matched++
			}
		}
		if matched > best {
			start, best = i, matched
		}
		if matched == len(terms) || i+size >= len(chars) {
			break
		}
	}
	end := min(start+size, len(chars))
	snippet := string(chars[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(chars) {
		snippet += "…"
	}
	return snippet
}
