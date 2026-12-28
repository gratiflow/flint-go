package e2etest_test

import (
	"os"
	"path/filepath"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
)

func TestResourceConnectionDeleteRestore(t *testing.T) {
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "business.sqlite")
			if backend.variable != "" {
				dsn = os.Getenv(backend.variable)
				if dsn == "" {
					t.Skip("set " + backend.variable + " to a disposable database")
				}
			}
			business := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{backend.driver}},
				laraveltest.Env(map[string]string{"DATABASE_URL": dsn}))
			checkConnectedDeleteRestore(t, business)
		})
	}
}
