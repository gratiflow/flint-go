package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestResourceConnectionHistory(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		h, business := historyBusiness(t, true)
		checkBusinessHistory(h.actor(), business, t, h)
	})
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"postgres", "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			dsn := os.Getenv(backend.variable)
			if dsn == "" {
				t.Skip("set " + backend.variable + " to a disposable database")
			}
			conn, err := db.Open(db.Config{URL: dsn}, backend.driver)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			h := historyFixtureOn(t, true, conn)
			checkBusinessHistory(h.actor(), conn.Context(h.actor()), t, h)
		})
	}
}
