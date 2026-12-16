package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
	"purecho-go/internal/auth"
	"purecho-go/internal/model"
	"purecho-go/internal/services/markdown"
)

type Store struct{ DB *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA foreign_keys=ON", "PRAGMA busy_timeout=5000"} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &Store{DB: db}
	if err := s.EnsureSchema(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.rebuildLegacySearchText(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare search text: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }
func (s *Store) EnsureSchema() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS post (id INTEGER PRIMARY KEY, title VARCHAR(200) NOT NULL, content TEXT NOT NULL, plain_text TEXT NOT NULL DEFAULT '', created_at DATETIME, updated_at DATETIME, is_page BOOLEAN DEFAULT 0, slug VARCHAR(200) UNIQUE, external_url TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS tag (id INTEGER PRIMARY KEY, name VARCHAR(50) UNIQUE NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS post_tags (post_id INTEGER NOT NULL REFERENCES post(id), tag_id INTEGER NOT NULL REFERENCES tag(id), PRIMARY KEY (post_id, tag_id))`,
		`CREATE TABLE IF NOT EXISTS admin_password (id INTEGER PRIMARY KEY, password_hash VARCHAR(256))`,
	}
	for _, q := range queries {
		if _, err := s.DB.Exec(q); err != nil {
			return err
		}
	}
	if _, err := s.DB.Exec(`CREATE INDEX IF NOT EXISTS post_type_created_id ON post(is_page, created_at DESC, id ASC)`); err != nil {
		return err
	}
	// Databases made by older PurEcho revisions may not have this column.
	if _, err := s.DB.Exec(`ALTER TABLE post ADD COLUMN plain_text TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	if _, err := s.DB.Exec(`ALTER TABLE post ADD COLUMN external_url TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	return nil
}

func (s *Store) EnsureAdmin() error {
	_, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS admin_password (id INTEGER PRIMARY KEY, password_hash VARCHAR(256))`)
	return err
}
func (s *Store) CreateInitialAdminIfNeeded() (string, error) {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM admin_password`).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return "", nil
	}
	password, err := auth.RandomPassword()
	if err != nil {
		return "", err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", err
	}
	_, err = s.DB.Exec(`INSERT INTO admin_password(password_hash) VALUES(?)`, hash)
	return password, err
}
func (s *Store) PasswordHash(ctx context.Context) (string, error) {
	var hash string
	err := s.DB.QueryRowContext(ctx, `SELECT password_hash FROM admin_password ORDER BY id LIMIT 1`).Scan(&hash)
	return hash, err
}
func (s *Store) CheckPassword(password string) bool {
	hash, err := s.PasswordHash(context.Background())
	return err == nil && auth.VerifyPassword(hash, password)
}

var ErrShortPassword = errors.New("密码至少需要 8 个字符")
var ErrIncorrectPassword = errors.New("原密码错误或已被修改")

func (s *Store) SetPassword(password string) error {
	if utf8.RuneCountInString(password) < 8 {
		return ErrShortPassword
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	res, err := s.DB.Exec(`UPDATE admin_password SET password_hash=? WHERE id=(SELECT id FROM admin_password ORDER BY id LIMIT 1)`, hash)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		_, err = s.DB.Exec(`INSERT INTO admin_password(password_hash) VALUES(?)`, hash)
	}
	return err
}

type Reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) ListPosts(ctx context.Context, pages bool, order string) ([]model.Post, error) {
	return ListPosts(ctx, s.DB, pages, order)
}

func ListPosts(ctx context.Context, db Reader, pages bool, order string) ([]model.Post, error) {
	if order != "updated" {
		order = "created"
	}
	col := "created_at"
	if order == "updated" {
		col = "updated_at"
	}
	out, err := readPosts(ctx, db, `SELECT id,title,content,plain_text,created_at,updated_at,is_page,slug,external_url FROM post WHERE is_page=? ORDER BY `+col+` DESC,id ASC`, pages)
	if err != nil {
		return nil, err
	}
	return out, PopulateTags(ctx, db, out)
}
func (s *Store) GetPost(ctx context.Context, slug string, page bool) (model.Post, error) {
	p, err := scanPost(s.DB.QueryRowContext(ctx, `SELECT id,title,content,plain_text,created_at,updated_at,is_page,slug,external_url FROM post WHERE slug=? AND is_page=?`, slug, page))
	if err != nil {
		return p, err
	}
	err = loadTags(ctx, s.DB, &p)
	return p, err
}
func (s *Store) GetByID(ctx context.Context, id int64) (model.Post, error) {
	p, err := scanPost(s.DB.QueryRowContext(ctx, `SELECT id,title,content,plain_text,created_at,updated_at,is_page,slug,external_url FROM post WHERE id=?`, id))
	if err != nil {
		return p, err
	}
	err = loadTags(ctx, s.DB, &p)
	return p, err
}
func loadTags(ctx context.Context, db Reader, p *model.Post) error {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.name FROM tag t JOIN post_tags pt ON t.id=pt.tag_id WHERE pt.post_id=? ORDER BY t.name`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t model.Tag
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return err
		}
		p.Tags = append(p.Tags, t)
	}
	return rows.Err()
}
func (s *Store) Tags(ctx context.Context) ([]model.Tag, error) {
	return Tags(ctx, s.DB)
}

func Tags(ctx context.Context, db Reader) ([]model.Tag, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.name,COUNT(p.id) FROM tag t LEFT JOIN post_tags pt ON t.id=pt.tag_id LEFT JOIN post p ON p.id=pt.post_id AND NOT COALESCE(p.is_page,0) GROUP BY t.id,t.name ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Tag
	for rows.Next() {
		var t model.Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s *Store) PostsByTag(ctx context.Context, name string) ([]model.Post, error) {
	out, err := readPosts(ctx, s.DB, `SELECT p.id,p.title,p.content,p.plain_text,p.created_at,p.updated_at,p.is_page,p.slug,p.external_url FROM post p JOIN post_tags pt ON p.id=pt.post_id JOIN tag t ON t.id=pt.tag_id WHERE t.name=? AND NOT COALESCE(p.is_page,0) ORDER BY p.created_at DESC,p.id ASC`, name)
	if err != nil {
		return nil, err
	}
	return out, PopulateTags(ctx, s.DB, out)
}

type scanner interface{ Scan(...any) error }

func scanPost(row scanner) (model.Post, error) {
	var p model.Post
	var created, updated sql.NullString
	var page sql.NullBool
	err := row.Scan(&p.ID, &p.Title, &p.Content, &p.PlainText, &created, &updated, &page, &p.Slug, &p.ExternalURL)
	if err != nil {
		return p, err
	}
	p.CreatedAt = parseTime(created.String)
	p.UpdatedAt = parseTime(updated.String)
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = p.UpdatedAt
	}
	p.IsPage = page.Bool
	return p, nil
}
func parseTime(v string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999", "2006-01-02 15:04:05", "2006-01-02T15:04:05.999999", "2006-01-02T15:04:05"} {
		if t, e := time.ParseInLocation(layout, v, time.FixedZone("CST", 8*3600)); e == nil && t.Year() > 1 {
			return t
		}
	}
	return time.Time{}
}
func formatTime(t time.Time) string { return t.Format("2006-01-02 15:04:05.999999") }
func ValidSlug(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func ValidExternalURL(value string) bool {
	if strings.ContainsRune(value, '\\') || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return false
	}
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func (s *Store) SavePost(ctx context.Context, p model.Post, tags []string) error {
	if !ValidSlug(p.Slug) {
		return fmt.Errorf("invalid slug")
	}
	if p.ExternalURL != "" && (!p.IsPage || !ValidExternalURL(p.ExternalURL)) {
		return fmt.Errorf("invalid external page URL")
	}
	if p.IsPage {
		tags = nil
	}
	p.PlainText = markdown.Plain(p.Content)
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if p.ID == 0 {
		res, e := tx.ExecContext(ctx, `INSERT INTO post(title,content,plain_text,created_at,updated_at,is_page,slug,external_url) VALUES(?,?,?,?,?,?,?,?)`, p.Title, p.Content, p.PlainText, formatTime(p.CreatedAt), formatTime(p.UpdatedAt), p.IsPage, p.Slug, p.ExternalURL)
		if e != nil {
			return e
		}
		p.ID, e = res.LastInsertId()
		if e != nil {
			return e
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE post SET title=?,content=?,plain_text=?,updated_at=?,is_page=?,slug=?,external_url=? WHERE id=?`, p.Title, p.Content, p.PlainText, formatTime(p.UpdatedAt), p.IsPage, p.Slug, p.ExternalURL, p.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM post_tags WHERE post_id=?`, p.ID); err != nil {
			return err
		}
	}
	for _, name := range unique(tags) {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag(name) VALUES(?)`, name); err != nil {
			return err
		}
		var id int64
		if err = tx.QueryRowContext(ctx, `SELECT id FROM tag WHERE name=?`, name).Scan(&id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO post_tags(post_id,tag_id) VALUES(?,?)`, p.ID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func unique(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, x := range in {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
func (s *Store) DeletePost(ctx context.Context, id int64) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, `DELETE FROM post_tags WHERE post_id=?`, id); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM post WHERE id=?`, id); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM tag WHERE id NOT IN (SELECT tag_id FROM post_tags)`); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) ChangePassword(old, new string) error {
	if utf8.RuneCountInString(new) < 8 {
		return ErrShortPassword
	}
	hash, err := s.PasswordHash(context.Background())
	if err != nil {
		return err
	}
	if !auth.VerifyPassword(hash, old) {
		return ErrIncorrectPassword
	}
	newHash, err := auth.HashPassword(new)
	if err != nil {
		return err
	}
	result, err := s.DB.Exec(`UPDATE admin_password SET password_hash=? WHERE id=(SELECT id FROM admin_password ORDER BY id LIMIT 1) AND password_hash=?`, newHash, hash)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrIncorrectPassword
	}
	return err
}
