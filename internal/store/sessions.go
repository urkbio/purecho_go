package store

import (
	"context"
	"time"
)

func (s *Store) CreateAdminSession(ctx context.Context, token, binding string, expires time.Time) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM admin_session WHERE expires_at<=?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO admin_session(token,password_binding,expires_at) VALUES(?,?,?)`, token, binding, expires.Unix())
	return err
}

func (s *Store) AdminSession(ctx context.Context, token string) (binding, passwordHash string, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT password_binding,
		(SELECT password_hash FROM admin_password ORDER BY id LIMIT 1)
		FROM admin_session WHERE token=? AND expires_at>?`, token, time.Now().Unix()).Scan(&binding, &passwordHash)
	return binding, passwordHash, err
}

func (s *Store) DeleteAdminSession(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM admin_session WHERE token=?`, token)
	return err
}
