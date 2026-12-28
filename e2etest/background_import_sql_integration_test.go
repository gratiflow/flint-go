package e2etest_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestQueuedImportExplicitPanelPool(t *testing.T) {
	t.Parallel()
	for _, backend := range []struct {
		name   string
		driver db.Driver
	}{{"SQLITE", sqlite.Driver}, {"POSTGRES", postgres.Driver}, {"MYSQL", mysql.Driver}} {
		t.Run(backend.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv("FLINT_TEST_IMPORT_SHARED_" + backend.name + "_URL")
			if backend.driver == sqlite.Driver {
				dsn = "sqlite:" + filepath.Join(t.TempDir(), "panel.sqlite")
			} else if dsn == "" {
				t.Skip("set a disposable shared import database")
			}
			testSharedImport(t, dsn, backend.driver)
		})
	}
}
