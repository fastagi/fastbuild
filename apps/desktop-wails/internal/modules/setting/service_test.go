package setting

import (
	"context"
	"errors"
	"testing"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/database"
)

func TestUpdateKeepsValidSettingsOnly(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := NewService(db)

	if got, err := service.Get(ctx); err != nil || got != domain.DefaultSettings() {
		t.Fatalf("first run: got %+v, %v; want the defaults", got, err)
	}
	want := domain.Settings{Theme: domain.ThemeDark, KeepRunning: false}
	if err := service.Update(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := service.Update(ctx, domain.Settings{Theme: "neon"}); !errors.Is(err, domain.ErrInvalidTheme) {
		t.Fatalf("got %v, want ErrInvalidTheme", err)
	}
	if got, err := service.Get(ctx); err != nil || got != want {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
}
