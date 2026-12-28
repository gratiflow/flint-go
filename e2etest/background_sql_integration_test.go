package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestBackgroundOperations(t *testing.T) {
	t.Parallel()
	for _, engine := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", nil},
		{"postgres", "FLINT_TEST_OPERATIONS_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_OPERATIONS_MYSQL_URL", mysql.Driver},
	} {
		t.Run(engine.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip("requires a dedicated disposable operations database")
			}
			scope := &reportTenant{current: "north"}
			h := operationFixture(t, engine.driver, dsn, scope)
			if engine.env == "" {
				db.From(h.actor()).Pool().SetMaxOpenConns(1)
			}
			checkQueuedExport(t, h, scope)
		})
	}
}
