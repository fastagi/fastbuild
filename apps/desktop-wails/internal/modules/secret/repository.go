package secret

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

type repository struct{ db *sql.DB }

func (r repository) list(ctx context.Context) ([]domain.SecretInfo, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT name, updated_at FROM secrets ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var infos []domain.SecretInfo
	for rows.Next() {
		var info domain.SecretInfo
		var updated int64
		if err := rows.Scan(&info.Name, &updated); err != nil {
			return nil, fmt.Errorf("list secrets: %w", err)
		}
		info.UpdatedAt = time.Unix(updated, 0)
		infos = append(infos, info)
	}
	return infos, rows.Err()
}

func (r repository) upsert(ctx context.Context, info domain.SecretInfo) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO secrets (name, updated_at) VALUES (?, ?)
		 ON CONFLICT (name) DO UPDATE SET updated_at = excluded.updated_at`,
		info.Name, info.UpdatedAt.Unix())
	if err != nil {
		return fmt.Errorf("record secret: %w", err)
	}
	return nil
}

func (r repository) delete(ctx context.Context, name string) error {
	if _, err := r.db.ExecContext(ctx, "DELETE FROM secrets WHERE name = ?", name); err != nil {
		return fmt.Errorf("delete secret record: %w", err)
	}
	return nil
}
