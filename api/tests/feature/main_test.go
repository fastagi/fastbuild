package feature

import (
	"os"
	"testing"

	test_platform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// TestMain drops the migrated template databases this process built.
func TestMain(m *testing.M) {
	os.Exit(test_platform.RunWithPostgresCleanup(m))
}
