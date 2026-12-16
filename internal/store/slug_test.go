package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"purecho-go/internal/model"
)

func TestAutomaticSlugRetriesOnlyForGeneratedSlugs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blog.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE post (
		id INTEGER PRIMARY KEY,title TEXT NOT NULL,content TEXT NOT NULL,
		created_at DATETIME,updated_at DATETIME,is_page BOOLEAN,slug TEXT
	)`)
	closeErr := legacy.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create schema without a unique slug index: %v, %v", err, closeErr)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	created := time.Date(2026, 12, 17, 10, 11, 12, 0, time.UTC)
	base := created.Local().Format("2006-01-02-150405")
	for i, post := range []model.Post{
		{Title: "First", CreatedAt: created},
		{Title: "Second", CreatedAt: created, IsPage: true},
		{Title: "Third", CreatedAt: created},
	} {
		if err := s.SavePost(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
		want := []string{base, base + "-2", base + "-3"}[i]
		if post.ID == 0 || post.Slug != want {
			t.Fatalf("caller did not receive saved ID and slug: %+v", post)
		}
	}
	for _, want := range []struct {
		slug, title string
		page        bool
	}{{base, "First", false}, {base + "-2", "Second", true}, {base + "-3", "Third", false}} {
		post, err := s.GetPost(ctx, want.slug, want.page)
		if err != nil || post.Title != want.title {
			t.Fatalf("slug %q maps to %q, err=%v", want.slug, post.Title, err)
		}
	}
	if err := s.SavePost(ctx, &model.Post{Title: "Duplicate", Slug: base}, nil); err == nil {
		t.Fatal("accepted duplicate manual slug")
	}
	if err := s.SavePost(ctx, &model.Post{Title: "New article", Slug: "中文"}, nil); err == nil {
		t.Fatal("accepted a non-ASCII slug for a new article")
	}
}
