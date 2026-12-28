package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestRolePreviewRetainsViewerRecordScopeAndBlocksCRUDWrites(t *testing.T) {
	t.Parallel()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		runPreviewScopedCRUD(t, "", nil)
	})
	for _, engine := range []struct {
		name   string
		env    string
		driver db.Driver
	}{
		{"postgres", "FLINT_TEST_PREVIEW_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_PREVIEW_MYSQL_URL", mysql.Driver},
	} {
		t.Run(engine.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(engine.env)
			if dsn == "" {
				t.Skip("Set " + engine.env + " to an empty disposable database.")
			}
			runPreviewScopedCRUD(t, dsn, engine.driver)
		})
	}
}
