package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"

	"github.com/gratiflow/flint-go"
)

func TestQueueMonitorDatabases(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"PostgreSQL", "FLINT_TEST_QUEUE_MONITOR_POSTGRES_URL", postgres.Driver},
		{"MySQL", "FLINT_TEST_QUEUE_MONITOR_MYSQL_URL", mysql.Driver},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(fixture.env)
			if dsn == "" {
				t.Skip("requires a disposable database")
			}
			checkQueueMonitor(t, queueMonitorApp(t, flint.React, fixture.driver, dsn, true))
		})
	}
}
