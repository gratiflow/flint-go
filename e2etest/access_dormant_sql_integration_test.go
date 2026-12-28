package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
)

func TestDormantPermissionsSurviveRoleEdit(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		db, env string
		driver  db.Driver
	}{
		{db: "sqlite"},
		{db: "postgres", env: "FLINT_TEST_DORMANT_POSTGRES_URL", driver: postgres.Driver},
		{db: "mysql", env: "FLINT_TEST_DORMANT_MYSQL_URL", driver: mysql.Driver},
	} {
		t.Run(test.db, func(t *testing.T) {
			t.Parallel()
			setup := newDormantAccessFixture(t)
			if test.env != "" {
				url := os.Getenv(test.env)
				if url == "" {
					t.Skipf("%s must point to an empty disposable test database", test.env)
				}
				setup.options.Env = setup.options.Env.With(map[string]string{"DATABASE_URL": url})
				setup.options.Drivers = []db.Driver{test.driver}
			}
			setup.testFeatureCycle(t)
		})
	}
}
