package e2etest_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"

	"github.com/gratiflow/flint-go"
)

func TestWorkflowMonitorSummary(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		name, env string
		driver    db.Driver
	}{
		{name: "SQLite"},
		{"PostgreSQL", "FLINT_TEST_WORKFLOW_SUMMARY_POSTGRES_URL", postgres.Driver},
		{"MySQL", "FLINT_TEST_WORKFLOW_SUMMARY_MYSQL_URL", mysql.Driver},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()
			variants := []flint.Client{flint.React}
			dsn := os.Getenv(fixture.env)
			if fixture.env == "" {
				dsn = ""
				variants = append(variants, flint.Vue)
			} else if dsn == "" {
				t.Skip("set " + fixture.env + " to a dedicated disposable database")
			}
			for _, variant := range variants {
				t.Run(string(variant), func(t *testing.T) {
					t.Parallel()
					journal := dsn
					if journal == "" {
						journal = "sqlite:" + filepath.Join(t.TempDir(), "journal.sqlite")
					}
					workflowSummaryHTTP(t, variant, fixture.driver, journal)
				})
			}
		})
	}
}
