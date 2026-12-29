package admininvite_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
)

func TestInvitationRunsOnLaravelWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	fixtures := []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_INVITE_WORKFLOW_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_INVITE_WORKFLOW_MYSQL_URL", mysql.Driver},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "invitations.sqlite")
			if fixture.env != "" {
				dsn = os.Getenv(fixture.env)
				if dsn == "" {
					t.Skip("set " + fixture.env + " to a disposable empty database")
				}
			}
			exerciseInvitation(t, dsn, fixture.driver)
		})
	}
}
