package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"purecho-go/internal/services/markdown"
	"purecho-go/internal/store"
)

type Backup struct {
	Version    string       `json:"version"`
	ExportedAt string       `json:"exported_at"`
	Posts      []BackupPost `json:"posts"`
	Tags       []BackupTag  `json:"tags"`
}
type BackupPost struct {
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	IsPage      bool     `json:"is_page"`
	Slug        string   `json:"slug"`
	ExternalURL string   `json:"external_url,omitempty"`
	Tags        []string `json:"tags"`
}
type BackupTag struct {
	Name string `json:"name"`
}

func Load(r io.Reader) (Backup, error) {
	var b Backup
	limited := &io.LimitedReader{R: r, N: (128 << 20) + 1}
	dec := json.NewDecoder(limited)
	if err := dec.Decode(&b); err != nil {
		return b, err
	}
	if b.Posts == nil || b.Tags == nil {
		return b, fmt.Errorf("文件格式错误：缺少 posts 或 tags 字段")
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF || limited.N == 0 {
		return b, fmt.Errorf("备份超出大小限制或包含多余数据")
	}
	return b, nil
}
func Export(ctx context.Context, s *store.Store, dir string) (string, int, int, error) {
	backup, err := readSnapshot(ctx, s)
	if err != nil {
		return "", 0, 0, err
	}
	path, err := writeSnapshot(dir, backup)
	if err != nil {
		return "", 0, 0, err
	}
	return path, len(backup.Posts), len(backup.Tags), nil
}

func readSnapshot(ctx context.Context, s *store.Store) (Backup, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Backup{}, err
	}
	defer tx.Rollback()
	backup, err := loadSnapshot(ctx, tx)
	if err != nil {
		return Backup{}, err
	}
	return backup, tx.Commit()
}

func loadSnapshot(ctx context.Context, db store.Reader) (Backup, error) {
	posts, e := store.ListPosts(ctx, db, false, "created")
	if e != nil {
		return Backup{}, e
	}
	pages, e := store.ListPosts(ctx, db, true, "created")
	if e != nil {
		return Backup{}, e
	}
	posts = append(posts, pages...)
	tags, e := store.Tags(ctx, db)
	if e != nil {
		return Backup{}, e
	}
	b := Backup{Version: "1.0", ExportedAt: time.Now().Format("2006-01-02T15:04:05.000000"), Posts: []BackupPost{}, Tags: []BackupTag{}}
	for _, t := range tags {
		b.Tags = append(b.Tags, BackupTag{Name: t.Name})
	}
	for _, p := range posts {
		names := []string{}
		for _, t := range p.Tags {
			names = append(names, t.Name)
		}
		b.Posts = append(b.Posts, BackupPost{Title: p.Title, Content: p.Content, CreatedAt: p.CreatedAt.Format("2006-01-02T15:04:05.000000"), UpdatedAt: p.UpdatedAt.Format("2006-01-02T15:04:05.000000"), IsPage: p.IsPage, Slug: p.Slug, ExternalURL: p.ExternalURL, Tags: names})
	}
	return b, nil
}

func writeSnapshot(dir string, b Backup) (string, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	f, e := os.CreateTemp(dir, "backup_"+time.Now().Format("20060102_150405")+"_*.json")
	if e != nil {
		return "", e
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	e = enc.Encode(b)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		_ = os.Remove(f.Name())
		return "", e
	}
	if closeErr != nil {
		_ = os.Remove(f.Name())
		return "", closeErr
	}
	return f.Name(), nil
}

type InvalidSlugError struct{ Entry int }

func (e *InvalidSlugError) Error() string {
	return fmt.Sprintf("备份中第 %d 条内容的 URL 标识无效，未导入任何记录", e.Entry)
}

func Import(ctx context.Context, s *store.Store, b Backup) (int, error) {
	for i, p := range b.Posts {
		if !store.ValidSlug(p.Slug) {
			return 0, &InvalidSlugError{Entry: i + 1}
		}
		if p.ExternalURL != "" && (!p.IsPage || !store.ValidExternalURL(p.ExternalURL)) {
			return 0, fmt.Errorf("备份中第 %d 条内容的外链地址无效", i+1)
		}
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	importedAt := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05.999999")
	count := 0
	for _, td := range b.Tags {
		if strings.TrimSpace(td.Name) == "" {
			continue
		}
		res, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag(name) VALUES(?)`, td.Name)
		if e != nil {
			return 0, e
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	for _, p := range b.Posts {
		var found int
		e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM post WHERE slug=?`, p.Slug).Scan(&found)
		if e != nil {
			return 0, e
		}
		if found > 0 {
			continue
		}
		created := parseBackupTime(p.CreatedAt)
		updated := parseBackupTime(p.UpdatedAt)
		if created == "" {
			created = updated
			if created == "" {
				created = importedAt
			}
		}
		if updated == "" {
			updated = created
		}
		plain := markdown.Plain(p.Content)
		if _, e = tx.ExecContext(ctx, `INSERT INTO post(title,content,plain_text,created_at,updated_at,is_page,slug,external_url) VALUES(?,?,?,?,?,?,?,?)`, p.Title, p.Content, plain, created, updated, p.IsPage, p.Slug, p.ExternalURL); e != nil {
			return 0, e
		}
		var postID int64
		if e = tx.QueryRowContext(ctx, `SELECT id FROM post WHERE slug=?`, p.Slug).Scan(&postID); e != nil {
			return 0, e
		}
		for _, name := range p.Tags {
			if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag(name) VALUES(?)`, name); e != nil {
				return 0, e
			}
			var tagID int64
			if e = tx.QueryRowContext(ctx, `SELECT id FROM tag WHERE name=?`, name).Scan(&tagID); e != nil {
				return 0, e
			}
			if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO post_tags(post_id,tag_id) VALUES(?,?)`, postID, tagID); e != nil {
				return 0, e
			}
		}
		count++
	}
	if e = tx.Commit(); e != nil {
		return 0, e
	}
	return count, nil
}
func ExportAndClear(ctx context.Context, s *store.Store, dir string) (string, int, int, error) {
	backup, e := readSnapshot(ctx, s)
	if e != nil {
		return "", 0, 0, e
	}
	path, e := writeSnapshot(dir, backup)
	if e != nil {
		return "", 0, 0, e
	}
	f, e := os.Open(path)
	if e != nil {
		return "", 0, 0, e
	}
	written, e := Load(f)
	closeErr := f.Close()
	if e != nil {
		return "", 0, 0, e
	}
	if closeErr != nil {
		return "", 0, 0, closeErr
	}
	if !reflect.DeepEqual(written, backup) {
		return "", 0, 0, fmt.Errorf("saved backup does not match the database snapshot")
	}
	if err := clearSnapshot(ctx, s, backup); err != nil {
		return "", 0, 0, err
	}
	return path, len(backup.Posts), len(backup.Tags), nil
}

var ErrBackupChanged = errors.New("content changed while the backup was being written")

func clearSnapshot(ctx context.Context, s *store.Store, backup Backup) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := loadSnapshot(ctx, tx)
	if err != nil {
		return err
	}
	// Compare and delete in the same transaction so edits after export are kept.
	if !reflect.DeepEqual(current.Posts, backup.Posts) || !reflect.DeepEqual(current.Tags, backup.Tags) {
		return ErrBackupChanged
	}
	var postCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM post`).Scan(&postCount); err != nil {
		return err
	}
	if postCount != len(current.Posts) {
		return fmt.Errorf("the backup is missing %d database entries", postCount-len(current.Posts))
	}
	for _, q := range []string{`DELETE FROM post_tags`, `DELETE FROM post`, `DELETE FROM tag`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func parseBackupTime(s string) string {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02 15:04:05.999999", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, e := time.ParseInLocation(layout, s, time.FixedZone("CST", 8*3600)); e == nil && t.Year() > 1 {
			return t.Format("2006-01-02 15:04:05.999999")
		}
	}
	return ""
}
