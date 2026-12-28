package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"

	"github.com/gratiflow/flint-go"
)

func TestWorkflowMonitorHTTP(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		name, env string
		driver    db.Driver
	}{
		{name: "SQLite"},
		{"PostgreSQL", "FLINT_TEST_WORKFLOW_MONITOR_POSTGRES_URL", postgres.Driver},
		{"MySQL", "FLINT_TEST_WORKFLOW_MONITOR_MYSQL_URL", mysql.Driver},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(fixture.env)
			if fixture.env != "" && dsn == "" {
				t.Skip("set " + fixture.env + " to a dedicated disposable database")
			}
			variants := []flint.Client{flint.React, flint.Vue}
			if dsn != "" {
				variants = variants[:1]
			}
			for _, variant := range variants {
				t.Run(string(variant), func(t *testing.T) {
					t.Parallel()
					workflowMonitorHTTP(t, variant, fixture.driver, dsn)
				})
			}
		})
	}
}
