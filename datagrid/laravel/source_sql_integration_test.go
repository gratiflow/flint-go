package laravel_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestModelSourceScopesBeforeFilteringAndPaging(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	for _, fixture := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_GRID_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_GRID_MYSQL_URL", mysql.Driver},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "grid.sqlite")
			if fixture.env != "" {
				dsn = os.Getenv(fixture.env)
				if dsn == "" {
					t.Skip("Set " + fixture.env + " to a disposable database.")
				}
			}
			checkModelSource(t, dsn, fixture.driver)
		})
	}
}
