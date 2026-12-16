package search

import (
	"testing"

	"purecho-go/internal/model"
)

func TestMatcherScoresTitleAndBody(t *testing.T) {
	matcher := NewMatcher("NEEDLE")
	for _, tc := range []struct {
		title string
		body  string
		score float64
	}{
		{"needle title", "nothing", .7},
		{"other title", "needle body", .3},
		{"needle title", "needle body", 1},
		{"other title", "other body", 0},
	} {
		if got := matcher.Score(model.Post{Title: tc.title, PlainText: tc.body}); got != tc.score {
			t.Errorf("score for %q / %q = %v, want %v", tc.title, tc.body, got, tc.score)
		}
	}
}
