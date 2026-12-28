package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestMCPAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", nil},
		{"postgres", "FLINT_TEST_MCP_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_MCP_MYSQL_URL", mysql.Driver},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("provide an isolated database: " + tc.env)
			}
			f, _ := mcpSetup(t, dsn, tc.driver)
			checkMCPAccess(t, f)
		})
	}
}
