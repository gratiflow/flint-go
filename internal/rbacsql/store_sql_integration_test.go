package rbacsql_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestStore(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("full suite")
	}

	tests := []struct {
		name   string
		env    string
		driver db.Driver
	}{
		{name: "sqlite", driver: sqlite.Driver},
		{name: "postgres", driver: postgres.Driver, env: "FLINT_TEST_RBAC_POSTGRES_URL"},
		{name: "mysql", driver: mysql.Driver, env: "FLINT_TEST_RBAC_MYSQL_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			url := "sqlite:" + filepath.Join(t.TempDir(), "access.sqlite")
			if tt.env != "" {
				url = os.Getenv(tt.env)
				if url == "" {
					t.Skip("set " + tt.env + " to a disposable fixture database")
				}
			}
			runStore(t, url, tt.driver)
		})
	}
}
