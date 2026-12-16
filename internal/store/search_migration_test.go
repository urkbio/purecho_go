package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLegacySearchTextIsRebuiltOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blog.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE post (
		id INTEGER PRIMARY KEY, title TEXT NOT NULL, content TEXT NOT NULL,
		created_at DATETIME, updated_at DATETIME, is_page BOOLEAN DEFAULT 0, slug TEXT UNIQUE
	);
	INSERT INTO post (title,content,slug) VALUES ('Old article','**Äpfel**','old-article');`)
	closeErr := legacy.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create legacy database: %v, %v", err, closeErr)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	post, err := db.GetPost(t.Context(), "old-article", false)
	if err != nil || post.PlainText != "Äpfel" {
		t.Fatalf("legacy search text: %q, %v", post.PlainText, err)
	}
	if _, err := db.DB.Exec(`UPDATE post SET plain_text='already rebuilt' WHERE id=?`, post.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	post, err = db.GetPost(t.Context(), "old-article", false)
	if err != nil || post.PlainText != "already rebuilt" {
		t.Fatalf("migration was repeated: %q, %v", post.PlainText, err)
	}
}
