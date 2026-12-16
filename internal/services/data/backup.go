package data

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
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

const MaxBackupBytes = 128 << 20

func Load(r io.Reader) (Backup, error) {
	var b Backup
	limited := &io.LimitedReader{R: r, N: MaxBackupBytes + 1}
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
	posts, e := store.PostsForBackup(ctx, db)
	if e != nil {
		return Backup{}, e
	}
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

var ErrBackupNotRestorable = errors.New("backup cannot be restored")

func prepareBackupForImport(b Backup) (Backup, error) {
	seen := make(map[string]struct{}, len(b.Posts))
	for i, p := range b.Posts {
		if p.ExternalURL != "" && (!p.IsPage || !store.ValidExternalURL(p.ExternalURL)) {
			return Backup{}, fmt.Errorf("备份中第 %d 条内容的外链地址无效", i+1)
		}
		if !store.ValidSlug(p.Slug) {
			continue
		}
		if _, duplicate := seen[p.Slug]; duplicate {
			return Backup{}, fmt.Errorf("备份中第 %d 条内容的 URL 标识重复", i+1)
		}
		seen[p.Slug] = struct{}{}
	}
	b.Posts = slices.Clone(b.Posts)
	for i := range b.Posts {
		p := &b.Posts[i]
		if store.ValidSlug(p.Slug) {
			continue
		}
		// Using the original record keeps retries stable without changing the backup file.
		raw, err := json.Marshal(p)
		if err != nil {
			return Backup{}, err
		}
		digest := sha256.Sum256(raw)
		base := fmt.Sprintf("import-%x", digest[:16])
		p.Slug = base
		for suffix := 2; ; suffix++ {
			if _, used := seen[p.Slug]; !used {
				break
			}
			p.Slug = fmt.Sprintf("%s-%d", base, suffix)
		}
		seen[p.Slug] = struct{}{}
	}
	return b, nil
}

func Import(ctx context.Context, s *store.Store, b Backup) (int, error) {
	b, err := prepareBackupForImport(b)
	if err != nil {
		return 0, errors.Join(ErrBackupNotRestorable, err)
	}
	plainText := make([]string, len(b.Posts))
	for i, p := range b.Posts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		plainText[i] = markdown.Plain(p.Content)
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	importedAt := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05.999999")
	count := 0
	for _, td := range b.Tags {
		_, created, e := store.EnsureTag(ctx, tx, td.Name)
		if e != nil {
			return 0, e
		}
		if created {
			count++
		}
	}
	for i, p := range b.Posts {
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
		var postID int64
		if e = tx.QueryRowContext(ctx, `INSERT INTO post(title,content,plain_text,created_at,updated_at,is_page,slug,external_url) VALUES(?,?,?,?,?,?,?,?) RETURNING id`, p.Title, p.Content, plainText[i], created, updated, p.IsPage, p.Slug, p.ExternalURL).Scan(&postID); e != nil {
			return 0, e
		}
		if e = store.AttachPostTags(ctx, tx, postID, p.IsPage, p.Tags); e != nil {
			return 0, e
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
	if _, e := prepareBackupForImport(backup); e != nil {
		return "", 0, 0, errors.Join(ErrBackupNotRestorable, e)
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
		return "", 0, 0, errors.Join(ErrBackupNotRestorable, e)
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
