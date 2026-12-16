package search

import (
	"testing"
	"time"

	"purecho-go/internal/model"
)

func TestSearchWeightsAndStableTieOrder(t *testing.T) {
	now := time.Now()
	posts := []model.Post{
		{Title: "needle title match", PlainText: "nothing", Slug: "title", CreatedAt: now},
		{Title: "content first", PlainText: "needle in body", Slug: "content-a", CreatedAt: now.Add(-time.Minute)},
		{Title: "content second", PlainText: "needle in body", Slug: "content-b", CreatedAt: now.Add(-2 * time.Minute)},
		{Title: "needle title", PlainText: "needle body", Slug: "both", CreatedAt: now.Add(-3 * time.Minute)},
	}
	got := Search(posts, "NEEDLE")
	if len(got) != 4 {
		t.Fatalf("got %d results", len(got))
	}
	if got[0].Post.Slug != "both" || got[0].Score != 1 {
		t.Fatalf("expected both-field match first, got %#v", got[0])
	}
	if got[1].Post.Slug != "title" || got[1].Score != .7 {
		t.Fatalf("title-only match should rank above body-only matches: %#v", got[1])
	}
	if got[2].Post.Slug != "content-a" || got[3].Post.Slug != "content-b" || got[2].Score != .3 || got[3].Score != .3 {
		t.Fatalf("equal body-only scores should preserve incoming time order: %s, %s", got[2].Post.Slug, got[3].Post.Slug)
	}
}
