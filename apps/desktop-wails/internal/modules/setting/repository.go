package setting

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

const (
	keyTheme       = "theme"
	keyKeepRunning = "keep_running"
)

type repository struct{ db *sql.DB }

// load overlays stored values on the defaults, so a new setting needs no migration.
func (r repository) load(ctx context.Context) (domain.Settings, error) {
	settings := domain.DefaultSettings()
	rows, err := r.db.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return settings, fmt.Errorf("load settings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return settings, fmt.Errorf("load settings: %w", err)
		}
		switch key {
		case keyTheme:
			settings.Theme = domain.Theme(value)
		case keyKeepRunning:
			settings.KeepRunning = value == "true"
		}
	}
	return settings, rows.Err()
}

func (r repository) save(ctx context.Context, settings domain.Settings) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?), (?, ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		keyTheme, string(settings.Theme), keyKeepRunning, strconv.FormatBool(settings.KeepRunning))
	if err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}
