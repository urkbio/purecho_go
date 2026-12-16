package data

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"purecho-go/internal/model"
	"purecho-go/internal/store"
)

func TestMissingBackupTimeUsesOtherDateOrImportTime(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	backup := Backup{Posts: []BackupPost{
		{Slug: "missing"},
		{Slug: "invalid", CreatedAt: "bad", UpdatedAt: "0001-01-01T00:00:00"},
		{Slug: "one-date", CreatedAt: "2025-01-02T03:04:05"},
	}}
	siteZone := time.FixedZone("CST", 8*3600)
	before := time.Now().In(siteZone).Add(-time.Second)
	if _, err := Import(t.Context(), s, backup); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"missing", "invalid", "one-date"} {
		post, err := s.GetPost(t.Context(), slug, false)
		if err != nil {
			t.Fatal(err)
		}
		if !post.CreatedAt.Equal(post.UpdatedAt) {
			t.Fatalf("%s timestamps differ: %+v", slug, post)
		}
		if slug == "one-date" {
			if got := post.CreatedAt.Format("2006-01-02T15:04:05"); got != "2025-01-02T03:04:05" {
				t.Fatalf("valid backup date changed: %s", got)
			}
		} else {
			// SQLite DATETIME values are stored as the site's wall-clock time.
			layout := "2006-01-02 15:04:05.999999"
			stored, err := time.ParseInLocation(layout, post.CreatedAt.Format(layout), siteZone)
			if err != nil || stored.Before(before) || stored.After(time.Now()) {
				t.Fatalf("%s date is outside the import window: %s", slug, post.CreatedAt)
			}
		}
	}
}

func TestClearSnapshotKeepsConcurrentChanges(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err := s.SavePost(ctx, &model.Post{Title: "Original", Slug: "original"}, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, err := readSnapshot(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePost(ctx, &model.Post{Title: "Concurrent", Slug: "concurrent"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := clearSnapshot(ctx, s, snapshot); !errors.Is(err, ErrBackupChanged) {
		t.Fatalf("expected backup conflict, got %v", err)
	}
	if count, err := store.CountPosts(ctx, s.DB, false); err != nil || count != 2 {
		t.Fatalf("content changed despite backup conflict: count=%d, err=%v", count, err)
	}
}

func TestExportAndClearIncludesLegacyRowsWithNullPageFlag(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	const slug = "浪浪山小妖怪"
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO post (title,content,slug,is_page) VALUES ('Legacy','Text',?,NULL)`, slug); err != nil {
		t.Fatal(err)
	}
	if count, err := store.CountPosts(ctx, s.DB, false); err != nil || count != 1 {
		t.Fatalf("legacy article missing from article count: %d, %v", count, err)
	}
	if p, err := s.GetPost(ctx, slug, false); err != nil || p.IsPage {
		t.Fatalf("legacy article cannot be opened: %+v, %v", p, err)
	}
	path, count, _, err := ExportAndClear(ctx, s, filepath.Join(dir, "backups"))
	if err != nil || count != 1 {
		t.Fatalf("export and clear: count=%d, err=%v", count, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load(strings.NewReader(string(raw)))
	if err != nil || len(b.Posts) != 1 || b.Posts[0].Slug != slug || b.Posts[0].IsPage {
		t.Fatalf("invalid legacy backup entry: %+v, err=%v", b.Posts, err)
	}
	var remaining int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM post`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("database was not cleared: %d, err=%v", remaining, err)
	}
	if count, err := Import(ctx, s, b); err != nil || count != 1 {
		t.Fatalf("could not restore the article with a Unicode slug: %d, %v", count, err)
	}
	restored, err := store.PostsPage(ctx, s.DB, false, false, 10, 0)
	if err != nil || len(restored) != 1 || !strings.HasPrefix(restored[0].Slug, "import-") {
		t.Fatalf("unexpected restored article: %+v, %v", restored, err)
	}
	post, err := s.GetPost(ctx, restored[0].Slug, false)
	if err != nil || post.Content != "Text" {
		t.Fatalf("restored article content: %+v, %v", post, err)
	}
}

func TestImportRepairsIncompatibleSlugsWithoutDuplicatingPosts(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	b := Backup{Posts: []BackupPost{
		{Title: "Unicode slug", Slug: "中文"},
		{Title: "Blank slug"},
		{Title: "Multiple URL segments", Slug: "a/b", IsPage: true},
		{Title: "Existing ASCII slug", Slug: "existing-2026"},
	}}
	if count, err := Import(ctx, s, b); err != nil || count != 4 {
		t.Fatalf("import count: %d, %v", count, err)
	}
	if count, err := Import(ctx, s, b); err != nil || count != 0 {
		t.Fatalf("repeated import should skip existing posts: %d, %v", count, err)
	}
	restored, err := store.PostsForBackup(ctx, s.DB)
	if err != nil || len(restored) != 4 {
		t.Fatalf("unexpected restored articles: %+v, %v", restored, err)
	}
	for _, p := range restored {
		if p.Title == "Existing ASCII slug" {
			if p.Slug != "existing-2026" {
				t.Fatalf("changed a compatible slug to %q", p.Slug)
			}
		} else if !store.ValidSlug(p.Slug) || !strings.HasPrefix(p.Slug, "import-") {
			t.Fatalf("generated an invalid slug %q", p.Slug)
		}
	}
}

func TestImportExportPurechoBackup(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	input := `{"version":"1.0","exported_at":"2026-12-16T12:00:00.123456","posts":[{"title":"Hello","content":"**world**","created_at":"2025-01-02T03:04:05.123456+08:00","updated_at":"2025-01-02T04:05:06.654321+08:00","is_page":false,"slug":"hello","tags":["go","blog"]},{"title":"About","content":"Page","created_at":"2025-01-03T03:04:05+08:00","updated_at":"2025-01-03T03:04:05+08:00","is_page":true,"slug":"about","tags":[]}],"tags":[{"name":"go"},{"name":"blog"}]}`
	b, err := Load(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	count, err := Import(context.Background(), s, b)
	if err != nil {
		t.Fatal(err)
	}
	if count != 4 {
		t.Fatalf("import count = %d, want 4 (2 tags + 2 posts)", count)
	}
	if n, err := Import(context.Background(), s, b); err != nil || n != 0 {
		t.Fatalf("duplicate import = %d, %v; want 0, nil", n, err)
	}
	path, postCount, tagCount, err := Export(context.Background(), s, filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if postCount != 2 || tagCount != 2 {
		t.Fatalf("export counts posts=%d tags=%d", postCount, tagCount)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var exported Backup
	if err := json.Unmarshal(contents, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.Version != "1.0" || len(exported.Posts) != 2 || len(exported.Tags) != 2 {
		t.Fatalf("unexpected exported shape: %#v", exported)
	}
	if strings.Contains(exported.Posts[0].CreatedAt, "+") || !strings.Contains(exported.Posts[0].CreatedAt, ".123456") {
		t.Fatalf("timestamp does not match PurEcho's naive ISO format: %s", exported.Posts[0].CreatedAt)
	}
	post, err := s.GetPost(t.Context(), "hello", false)
	if err != nil || post.PlainText != "world" {
		t.Fatalf("imported plain text: %q, %v", post.PlainText, err)
	}
	invalid := Backup{Posts: []BackupPost{{Slug: "valid"}, {Slug: "valid"}}}
	if _, err := Import(t.Context(), s, invalid); !errors.Is(err, ErrBackupNotRestorable) {
		t.Fatalf("expected rejection for repeated compatible slug, got %v", err)
	}
	clearPath, posts, tags, err := ExportAndClear(t.Context(), s, filepath.Join(dir, "backups"))
	if err != nil || clearPath == path || posts != 2 || tags != 2 {
		t.Fatalf("export and clear: %q, posts=%d, tags=%d, err=%v", clearPath, posts, tags, err)
	}
	remaining, err := store.PostsPage(t.Context(), s.DB, false, false, 10, 0)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("after clearing: %d posts, err=%v", len(remaining), err)
	}
}

func TestBackupPreservesExternalPage(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "blog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const destination = "https://example.com/docs?q=go#start"
	backup := Backup{Posts: []BackupPost{{Title: "Docs", Slug: "documentation", IsPage: true, ExternalURL: destination, Tags: []string{"legacy-page-tag"}}}, Tags: []BackupTag{{Name: "."}, {Name: ".."}}}
	if _, err := Import(t.Context(), s, backup); err != nil {
		t.Fatal(err)
	}
	path, _, _, err := Export(t.Context(), s, filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := Load(f)
	if err != nil || len(got.Posts) != 1 || got.Posts[0].ExternalURL != destination || len(got.Posts[0].Tags) != 0 || len(got.Tags) != 0 {
		t.Fatalf("exported external page: %+v, %v", got.Posts, err)
	}
}
