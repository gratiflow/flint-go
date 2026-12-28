package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestAdministratorInvitationHTTP(t *testing.T) {
	for _, entry := range []struct {
		name   string
		driver db.Driver
		env    string
	}{
		{name: "SQLite"},
		{"PostgreSQL", postgres.Driver, "FLINT_TEST_INVITE_POSTGRES_URL"},
		{"MySQL", mysql.Driver, "FLINT_TEST_INVITE_MYSQL_URL"},
	} {
		t.Run(entry.name, func(t *testing.T) {
			dsn := os.Getenv(entry.env)
			if entry.env != "" && dsn == "" {
				t.Skip("provide an isolated database: " + entry.env)
			}
			checkInvitationHTTP(t, entry.driver, dsn)
		})
	}
}
