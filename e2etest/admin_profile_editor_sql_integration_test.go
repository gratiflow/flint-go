package e2etest_test

import (
	"context"
	"os"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

func TestIndependentProfileEditor(t *testing.T) {
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_ADMIN_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_ADMIN_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			editor := profileEditorFixture()
			panel := flint.New(flint.Config{}, adminauth.Module(adminauth.Config{Profile: editor}))
			// The panel owns the form definition after construction.
			editor.Fields[0].Labels["ru"] = "changed"
			editor.Fields[0].Key = "id"
			editor.Load = nil
			options := appearanceAppOptions(t, panel, policyPrefix)
			options.Drivers = []db.Driver{backend.driver}
			if backend.variable != "" {
				dsn := os.Getenv(backend.variable)
				if dsn == "" {
					t.Skip("set " + backend.variable + " to a disposable database")
				}
				options.Env = options.Env.With(map[string]string{"DATABASE_URL": dsn})
			}
			options.Migrations = append(options.Migrations, db.Migration{
				Name: "2026_12_15_100000_test_profile_extras",
				Run: func(ctx context.Context) error {
					_, err := db.Exec(ctx, "CREATE TABLE profile_extras (account VARCHAR(64) PRIMARY KEY, extra VARCHAR(120) NOT NULL)")
					return err
				},
			})
			verifyIndependentProfileEditor(t, startPolicyBrowser(t, options, true))
		})
	}
}
