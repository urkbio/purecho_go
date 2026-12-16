package store

import (
	"context"
	"database/sql"
	"strings"

	"purecho-go/internal/model"
)

func (s *Store) TagByName(ctx context.Context, name string) (model.Tag, error) {
	var tag model.Tag
	err := s.DB.QueryRowContext(ctx, `SELECT id,name FROM tag WHERE name=?`, name).Scan(&tag.ID, &tag.Name)
	return tag, err
}

func ValidTagName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && name != "." && name != ".."
}

func EnsureTag(ctx context.Context, tx *sql.Tx, name string) (id int64, created bool, err error) {
	name = strings.TrimSpace(name)
	if !ValidTagName(name) {
		return 0, false, nil
	}
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag(name) VALUES(?)`, name)
	if err != nil {
		return 0, false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM tag WHERE name=?`, name).Scan(&id)
	return id, count == 1, err
}

func AttachPostTags(ctx context.Context, tx *sql.Tx, postID int64, isPage bool, names []string) error {
	if isPage {
		return nil
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, duplicate := seen[name]; duplicate {
			continue
		}
		seen[name] = struct{}{}
		id, _, err := EnsureTag(ctx, tx, name)
		if err != nil {
			return err
		}
		if id == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO post_tags(post_id,tag_id) VALUES(?,?)`, postID, id); err != nil {
			return err
		}
	}
	return nil
}
