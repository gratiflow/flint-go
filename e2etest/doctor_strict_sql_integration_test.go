package e2etest_test

import (
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

func TestDoctorStrictIndependentLogin(t *testing.T) {
	t.Parallel()
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_DOCTOR_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_DOCTOR_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			t.Parallel()
			panel := flint.New(flint.Config{}, adminauth.Module(), flint.Dashboard())
			options := appearanceAppOptions(t, panel, "check_")
			options.Env = options.Env.With(map[string]string{"APP_URL": recoveryOrigin, "BCRYPT_ROUNDS": "4"})
			if backend.variable != "" {
				options.Drivers = []db.Driver{backend.driver}
				dsn := os.Getenv(backend.variable)
				if dsn == "" {
					t.Skip("set " + backend.variable + " to an empty disposable database")
				}
				options.Env = options.Env.With(map[string]string{"DATABASE_URL": dsn})
			}
			verifyStrictLogin(t, options)
		})
	}
}
