package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestMCPProposals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", nil},
		{"postgres", "FLINT_TEST_MCP_PROPOSALS_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_MCP_PROPOSALS_MYSQL_URL", mysql.Driver},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("provide an isolated database: " + tc.env)
			}
			f := newMCPProposalFixture(t, dsn, tc.driver)
			id := f.checkCreate(t)
			f.checkUpdate(t, id)
			f.checkConflicts(t, id)
			if tc.env != "" {
				f.checkLockDeadline(t, id)
			}
			f.checkWithdrawal(t, id)
		})
	}
}
