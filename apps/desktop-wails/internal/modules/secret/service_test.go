package secret

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/database"
)

type memoryStore map[string]string

func (m memoryStore) Get(name string) (string, error) {
	if value, ok := m[name]; ok {
		return value, nil
	}
	return "", domain.ErrSecretAbsent
}
func (m memoryStore) Set(name, value string) error { m[name] = value; return nil }
func (m memoryStore) Delete(name string) error {
	if _, ok := m[name]; !ok {
		return domain.ErrSecretAbsent
	}
	delete(m, name)
	return nil
}

func newService(t *testing.T) (*Service, memoryStore, *sql.DB) {
	t.Helper()
	db, err := database.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memoryStore{}
	return NewService(db, store), store, db
}

func TestSaveListDelete(t *testing.T) {
	ctx := context.Background()
	service, store, _ := newService(t)
	for _, value := range []string{"first", "second"} {
		if err := service.Save(ctx, "api-key", value); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := service.List(ctx); err != nil || len(list) != 1 || list[0].Name != "api-key" {
		t.Fatalf("got %+v, %v", list, err)
	}
	if value, err := service.Value("api-key"); err != nil || value != "second" {
		t.Fatalf("got %q, %v", value, err)
	}
	for range 2 {
		if err := service.Delete(ctx, "api-key"); err != nil {
			t.Fatal(err)
		}
	}
	if len(store) != 0 {
		t.Fatalf("store still holds %v", store)
	}
	if _, err := service.Value("api-key"); !errors.Is(err, domain.ErrSecretNotFound) {
		t.Fatalf("got %v, want ErrSecretNotFound", err)
	}
}

func TestSaveRejectsBadInput(t *testing.T) {
	service, store, _ := newService(t)
	for _, test := range []struct {
		name, value string
		want        error
	}{
		{"", "v", domain.ErrSecretInvalidName},
		{"../up", "v", domain.ErrSecretInvalidName},
		{"ok", "", domain.ErrSecretEmptyValue},
	} {
		if err := service.Save(context.Background(), test.name, test.value); !errors.Is(err, test.want) {
			t.Errorf("Save(%q, %q): got %v, want %v", test.name, test.value, err, test.want)
		}
	}
	if len(store) != 0 {
		t.Fatalf("rejected input reached the store: %v", store)
	}
}

func TestSaveRestoresTheStoreWhenRecordingFails(t *testing.T) {
	service, store, db := newService(t)
	if err := service.Save(context.Background(), "kept", "old"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for _, name := range []string{"kept", "fresh"} {
		if err := service.Save(context.Background(), name, "new"); err == nil {
			t.Fatalf("saving %q without a database must fail", name)
		}
	}
	if len(store) != 1 || store["kept"] != "old" {
		t.Fatalf("got %v, want only the old value", store)
	}
}
