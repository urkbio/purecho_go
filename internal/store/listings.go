package store

import (
	"context"
	"fmt"
	"strings"

	"purecho-go/internal/model"
)

// PostsForBackup includes legacy rows without an is_page value as articles.
func PostsForBackup(ctx context.Context, db Reader) ([]model.Post, error) {
	posts, err := readPosts(ctx, db, `SELECT id,title,content,plain_text,created_at,updated_at,is_page,slug,external_url
		FROM post ORDER BY COALESCE(is_page,0),created_at DESC,id ASC`)
	if err != nil {
		return nil, err
	}
	return posts, PopulateTags(ctx, db, posts)
}

func CountPosts(ctx context.Context, db Reader, pages bool) (int, error) {
	var count int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM post WHERE COALESCE(is_page,0)=?`, pages).Scan(&count)
	return count, err
}

func postOrder(byUpdated bool) string {
	if byUpdated {
		return "updated_at DESC,id ASC"
	}
	return "created_at DESC,id ASC"
}

func PostsPage(ctx context.Context, db Reader, pages, byUpdated bool, limit, offset int) ([]model.Post, error) {
	posts, err := readPosts(ctx, db, `SELECT id,title,'','',created_at,updated_at,is_page,slug,external_url
		FROM post WHERE COALESCE(is_page,0)=? ORDER BY `+postOrder(byUpdated)+` LIMIT ? OFFSET ?`, pages, limit, offset)
	if err != nil {
		return nil, err
	}
	return posts, PopulateTags(ctx, db, posts)
}

func VisitArticlesForSearch(ctx context.Context, db Reader, byUpdated bool, visit func(model.Post)) error {
	rows, err := db.QueryContext(ctx, `SELECT id,title,plain_text FROM post WHERE COALESCE(is_page,0)=0 ORDER BY `+postOrder(byUpdated))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var post model.Post
		if err := rows.Scan(&post.ID, &post.Title, &post.PlainText); err != nil {
			return err
		}
		visit(post)
	}
	return rows.Err()
}

// ArticlesByID returns the articles in the caller's ranked order.
func ArticlesByID(ctx context.Context, db Reader, ids []int64) ([]model.Post, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	positions := make(map[int64]int, len(ids))
	for i, id := range ids {
		args[i] = id
		positions[id] = i
	}
	posts, err := readPosts(ctx, db, `SELECT id,title,'',plain_text,created_at,updated_at,is_page,slug,external_url
		FROM post WHERE COALESCE(is_page,0)=0 AND id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	if err := PopulateTags(ctx, db, posts); err != nil {
		return nil, err
	}
	ordered := make([]model.Post, len(posts))
	if len(posts) != len(ids) {
		return nil, fmt.Errorf("expected %d ranked articles, found %d", len(ids), len(posts))
	}
	for _, post := range posts {
		ordered[positions[post.ID]] = post
	}
	return ordered, nil
}

func (s *Store) RecentArticles(ctx context.Context, limit int) ([]model.Post, error) {
	posts, err := readPosts(ctx, s.DB, `SELECT id,title,content,'',created_at,updated_at,is_page,slug,external_url
		FROM post WHERE COALESCE(is_page,0)=0 ORDER BY created_at DESC,id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return posts, PopulateTags(ctx, s.DB, posts)
}

func (s *Store) SitemapPosts(ctx context.Context) ([]model.Post, error) {
	return readPosts(ctx, s.DB, `SELECT id,'','','',created_at,updated_at,is_page,slug,external_url
		FROM post WHERE external_url='' ORDER BY COALESCE(is_page,0),updated_at DESC,id ASC`)
}

func (s *Store) NavigationPages(ctx context.Context) ([]model.Post, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT title,slug,external_url FROM post WHERE is_page=1 ORDER BY created_at DESC,id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []model.Post
	for rows.Next() {
		var page model.Post
		if err := rows.Scan(&page.Title, &page.Slug, &page.ExternalURL); err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	return pages, rows.Err()
}

func readPosts(ctx context.Context, db Reader, query string, args ...any) ([]model.Post, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []model.Post
	for rows.Next() {
		post, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		posts = append(posts, post)
	}
	return posts, rows.Err()
}

func PopulateTags(ctx context.Context, db Reader, posts []model.Post) error {
	// Keep each query below SQLite's bind parameter limit, including on older builds.
	const batchSize = 500
	for start := 0; start < len(posts); start += batchSize {
		batch := posts[start:min(start+batchSize, len(posts))]
		if err := loadTagBatch(ctx, db, batch); err != nil {
			return err
		}
	}
	return nil
}

func loadTagBatch(ctx context.Context, db Reader, posts []model.Post) error {
	positions := make(map[int64]int, len(posts))
	args := make([]any, len(posts))
	for i := range posts {
		positions[posts[i].ID] = i
		args[i] = posts[i].ID
		posts[i].Tags = nil
	}
	rows, err := db.QueryContext(ctx, `SELECT pt.post_id,t.id,t.name FROM post_tags pt
		JOIN tag t ON t.id=pt.tag_id WHERE pt.post_id IN (`+placeholders(len(args))+`)
		ORDER BY pt.post_id,t.name`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var tag model.Tag
		if err := rows.Scan(&id, &tag.ID, &tag.Name); err != nil {
			return err
		}
		i := positions[id]
		posts[i].Tags = append(posts[i].Tags, tag)
	}
	return rows.Err()
}

func placeholders(count int) string {
	return strings.Repeat("?,", count-1) + "?"
}
