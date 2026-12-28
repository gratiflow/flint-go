//go:build !flintfast

package importing_test

import (
	"errors"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestExecutionRecovery(t *testing.T) {
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_IMPORT_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_IMPORT_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			app, ctx := executionDatabase(t, backend.driver, backend.variable)
			testExecutionFences(t, ctx)
			testConcurrentClose(t, ctx, nil)
			testConcurrentClose(t, ctx, errors.New("abort before commit"))
			testExecutionRetention(t, ctx, app)
		})
	}
}
