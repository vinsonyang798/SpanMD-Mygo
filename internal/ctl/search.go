package ctl

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

const DefaultMaxSearchLimit = 20

type SearchDoc struct {
	Path    string
	Content string
	Dirty   bool
}

type SearchHit struct {
	Path    string  `json:"path"`
	Score   float64 `json:"score"`
	Dirty   bool    `json:"dirty"`
	Line    int     `json:"line"`
	Heading string  `json:"heading,omitempty"`
	Snippet string  `json:"snippet"`
}

func isCJKRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// Tokenize produces lowercased word tokens plus CJK bigrams (with single-rune
// fallback for single-character CJK runs/queries) for BM25 workspace search.
func Tokenize(text string) []string {
	var (
		tokens  []string
		wordBuf []rune
		cjkBuf  []rune
	)
	flushWord := func() {
		if len(wordBuf) == 0 {
			return
		}
		tokens = append(tokens, string(wordBuf))
		wordBuf = wordBuf[:0]
	}
	flushCJK := func() {
		if len(cjkBuf) == 0 {
			return
		}
		if len(cjkBuf) == 1 {
			tokens = append(tokens, string(cjkBuf))
		} else {
			for i := 0; i < len(cjkBuf)-1; i++ {
				tokens = append(tokens, string(cjkBuf[i:i+2]))
			}
			for _, r := range cjkBuf {
				tokens = append(tokens, string(r))
			}
		}
		cjkBuf = cjkBuf[:0]
	}

	for _, r := range strings.ToLower(text) {
		switch {
		case isCJKRune(r):
			flushWord()
			cjkBuf = append(cjkBuf, r)
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-':
			flushCJK()
			wordBuf = append(wordBuf, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func SearchWorkspace(docs []SearchDoc, query string, limit int) []SearchHit {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len(docs) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = DefaultMaxSearchLimit
	}
	if limit > 100 {
		limit = 100
	}

	qTokens := uniqueStrings(Tokenize(trimmed))
	qLow := strings.ToLower(trimmed)

	type indexedDoc struct {
		doc    SearchDoc
		norm   string
		tokens []string
		tf     map[string]int
	}
	indexed := make([]indexedDoc, len(docs))
	df := make(map[string]int, len(qTokens))
	var totalLen int
	for i, d := range docs {
		norm := NormalizeLF(d.Content)
		toks := Tokenize(d.Path + "\n" + norm)
		tf := make(map[string]int, len(toks))
		for _, tok := range toks {
			tf[tok]++
		}
		for _, qt := range qTokens {
			if tf[qt] > 0 {
				df[qt]++
			}
		}
		totalLen += len(toks)
		indexed[i] = indexedDoc{doc: d, norm: norm, tokens: toks, tf: tf}
	}

	avgLen := float64(max(1, totalLen)) / float64(len(docs))
	nDocs := float64(len(docs))
	const k1 = 1.2
	const b = 0.75

	var hits []SearchHit
	for _, d := range indexed {
		score := 0.0
		dl := float64(max(1, len(d.tokens)))
		for _, qt := range qTokens {
			tfVal := float64(d.tf[qt])
			if tfVal == 0 {
				continue
			}
			dfVal := float64(df[qt])
			idf := math.Log((nDocs-dfVal+0.5)/(dfVal+0.5) + 1.0)
			num := tfVal * (k1 + 1.0)
			den := tfVal + k1*(1.0-b+b*(dl/avgLen))
			score += idf * (num / den)
		}

		lowPath := strings.ToLower(d.doc.Path)
		lowBody := strings.ToLower(d.norm)
		exactBody := strings.Contains(lowBody, qLow)
		exactPath := strings.Contains(lowPath, qLow)
		if exactBody {
			score += 2.0
		}
		if exactPath {
			score += 2.5
		}
		if score <= 0 {
			continue
		}

		bestLine, snippet := findBestLineSnippet(d.norm, qLow, qTokens)
		heading := enclosingHeadingTitle(d.norm, bestLine)
		hits = append(hits, SearchHit{
			Path:    d.doc.Path,
			Score:   math.Round(score*1000) / 1000,
			Dirty:   d.doc.Dirty,
			Line:    bestLine,
			Heading: heading,
			Snippet: snippet,
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func findBestLineSnippet(norm, qLow string, qTokens []string) (int, string) {
	lines := strings.Split(norm, "\n")
	bestIdx := 0
	bestWeight := -1
	for i, line := range lines {
		low := strings.ToLower(line)
		w := 0
		if qLow != "" && strings.Contains(low, qLow) {
			w += 100
		}
		for _, tok := range qTokens {
			if strings.Contains(low, tok) {
				w += 10
			}
		}
		if w > bestWeight {
			bestWeight = w
			bestIdx = i
		}
	}
	if bestIdx >= len(lines) {
		bestIdx = 0
	}
	snip := strings.TrimSpace(lines[bestIdx])
	if len(snip) > 220 {
		snip = truncateUTF8Prefix(snip, 217) + "..."
	}
	return bestIdx + 1, snip
}

func enclosingHeadingTitle(norm string, line int) string {
	outline := ExtractOutline(norm)
	title := ""
	for _, it := range outline {
		if it.Line <= line {
			title = it.Title
		} else {
			break
		}
	}
	return title
}
