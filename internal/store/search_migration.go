package store

import (
	"context"
	"database/sql"

	"purecho-go/internal/services/markdown"
)

func (s *Store) rebuildLegacySearchText(ctx context.Context) error {
	const migration = "go_plain_text_v1"
	const nullPageMigration = "go_plain_text_null_pages"
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS purecho_migration (name TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	var applied, nullPagesApplied bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM purecho_migration WHERE name=?),
		EXISTS(SELECT 1 FROM purecho_migration WHERE name=?)`, migration, nullPageMigration).Scan(&applied, &nullPagesApplied); err != nil {
		return err
	}
	if nullPagesApplied {
		return nil
	}

	const batchSize = 64
	filter := "COALESCE(is_page,0)=0"
	if applied {
		filter = "is_page IS NULL"
	}
	baseQuery := `SELECT id,content FROM post WHERE ` + filter
	query := baseQuery + ` ORDER BY id LIMIT ?`
	args := []any{batchSize}
	for {
		lastID, count, err := rebuildSearchBatch(ctx, tx, query, args...)
		if err != nil {
			return err
		}
		if count < batchSize {
			break
		}
		query = baseQuery + ` AND id>? ORDER BY id LIMIT ?`
		args = []any{lastID, batchSize}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO purecho_migration(name) VALUES(?),(?)`, migration, nullPageMigration); err != nil {
		return err
	}
	return tx.Commit()
}

func rebuildSearchBatch(ctx context.Context, tx *sql.Tx, query string, args ...any) (int64, int, error) {
	type entry struct {
		id    int64
		plain string
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var batch []entry
	for rows.Next() {
		var id int64
		var content string
		if err := rows.Scan(&id, &content); err != nil {
			return 0, 0, err
		}
		batch = append(batch, entry{id, markdown.Plain(content)})
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, 0, err
	}
	var lastID int64
	for _, item := range batch {
		if _, err := tx.ExecContext(ctx, `UPDATE post SET plain_text=? WHERE id=?`, item.plain, item.id); err != nil {
			return 0, 0, err
		}
		lastID = item.id
	}
	return lastID, len(batch), nil
}
