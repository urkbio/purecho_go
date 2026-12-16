package search

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"purecho-go/internal/model"
)

type Matcher struct{ pattern *regexp.Regexp }

func NewMatcher(query string) Matcher {
	query = strings.TrimSpace(query)
	if query == "" {
		return Matcher{}
	}
	pattern, _ := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	return Matcher{pattern: pattern}
}

func (m Matcher) Score(post model.Post) float64 {
	if m.pattern == nil {
		return 0
	}
	score := 0.0
	if m.pattern.MatchString(post.Title) {
		score += 0.7
	}
	if m.pattern.MatchString(post.PlainText) {
		score += 0.3
	}
	return score
}

func (m Matcher) Match(post model.Post) model.SearchResult {
	score := m.Score(post)
	if score == 0 {
		return model.SearchResult{}
	}
	return model.SearchResult{
		Post: post, Score: score, TitleSegments: segments(post.Title, m.pattern),
		ExcerptSegments: excerpt(post.PlainText, m.pattern),
	}
}

func Search(posts []model.Post, query string) []model.SearchResult {
	matcher := NewMatcher(query)
	if matcher.pattern == nil {
		return nil
	}
	results := make([]model.SearchResult, 0)
	for _, post := range posts {
		if result := matcher.Match(post); result.Score > 0 {
			results = append(results, result)
		}
	}
	// Stable sorting preserves the caller's descending timestamp order on ties.
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	return results
}
func segments(s string, p *regexp.Regexp) []model.Segment {
	idx := p.FindAllStringIndex(s, -1)
	if len(idx) == 0 {
		return []model.Segment{{Text: s}}
	}
	out, at := []model.Segment{}, 0
	for _, m := range idx {
		if m[0] > at {
			out = append(out, model.Segment{Text: s[at:m[0]]})
		}
		out = append(out, model.Segment{Text: s[m[0]:m[1]], Hit: true})
		at = m[1]
	}
	if at < len(s) {
		out = append(out, model.Segment{Text: s[at:]})
	}
	return out
}
func excerpt(s string, p *regexp.Regexp) []model.Segment {
	m := p.FindStringIndex(s)
	if m == nil {
		return nil
	}
	runes := []rune(s)
	matchStart := utf8.RuneCountInString(s[:m[0]])
	matchEnd := matchStart + utf8.RuneCountInString(s[m[0]:m[1]])
	start := matchStart - 60
	if start < 0 {
		start = 0
	}
	end := start + 160
	if end < matchEnd {
		end = matchEnd
	}
	if end > len(runes) {
		end = len(runes)
	}
	if end-start < 160 {
		start = end - 160
		if start < 0 {
			start = 0
		}
	}
	prefix, suffix := "", ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(runes) {
		suffix = "…"
	}
	out := []model.Segment{}
	if prefix != "" {
		out = append(out, model.Segment{Text: prefix})
	}
	out = append(out, segments(string(runes[start:end]), p)...)
	if suffix != "" {
		out = append(out, model.Segment{Text: suffix})
	}
	return out
}
