package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestQueuedBusinessImport(t *testing.T) {
	t.Parallel()
	for _, backend := range []struct {
		name, engine string
		driver       db.Driver
		mixed        bool
	}{
		{"SQLITE", "SQLITE", sqlite.Driver, false},
		{"POSTGRES", "POSTGRES", postgres.Driver, false},
		{"MYSQL", "MYSQL", mysql.Driver, false},
		{"SQLITE_POSTGRES", "POSTGRES", postgres.Driver, true},
		{"SQLITE_MYSQL", "MYSQL", mysql.Driver, true},
	} {
		t.Run(backend.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv("FLINT_TEST_BACKGROUND_IMPORT_" + backend.engine + "_URL")
			panelDSN := os.Getenv("FLINT_TEST_IMPORT_PANEL_" + backend.engine + "_URL")
			if backend.mixed {
				dsn, panelDSN = os.Getenv("FLINT_TEST_IMPORT_MIXED_"+backend.engine+"_URL"), ""
			}
			if backend.driver != sqlite.Driver && (dsn == "" || !backend.mixed && panelDSN == "") {
				t.Skip("set the two disposable queued import databases")
			}
			f := connectedFixture(t, backend.driver, dsn, crypt.GenerateKey(crypt.AES256CBC), panelDSN, true)
			verifyBusinessImport(t, f)
		})
	}
}
