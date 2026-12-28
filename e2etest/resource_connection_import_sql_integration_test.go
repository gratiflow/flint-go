package e2etest_test

import (
	"errors"
	"os"
	"reflect"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/gratiflow/flint-go/resource"
)

func TestResourceConnectionImport(t *testing.T) {
	t.Parallel()
	for _, backend := range []struct {
		name, variable string
		driver         db.Driver
	}{
		{"sqlite", "", sqlite.Driver},
		{"postgres", "FLINT_TEST_IMPORT_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_IMPORT_MYSQL_URL", mysql.Driver},
	} {
		t.Run(backend.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(backend.variable)
			if backend.variable != "" && dsn == "" {
				t.Skip("set " + backend.variable + " to a disposable database")
			}
			f := connectedFixture(t, backend.driver, dsn, crypt.GenerateKey(crypt.AES256CBC), "", false, "name", "price")
			f.checkUniqueDrift(t)
			in := confirmFile(t, f.historyFixture, applyFile)
			f.assertUnchanged(t)
			f.checkRollback(t, in)
			f.validated = false
			report, err := f.panel.Records().ApplyImport(f.actor(), applyKey, in)
			if err != nil || report.Total != 3 || report.Created != 1 || report.Updated != 1 ||
				report.Unchanged != 1 || !f.validated {
				t.Fatalf("apply: %+v %v (validator in transaction: %v)", report, err, f.validated)
			}
			replay, err := f.panel.Records().ApplyImport(f.actor(), applyKey, in)
			if err != nil || !reflect.DeepEqual(report, replay) {
				t.Fatalf("replay: %+v %v", replay, err)
			}
			execConnectionFixture(t, f.actor(), "DELETE FROM import_staff")
			if _, err := f.panel.Records().ApplyImport(f.actor(), applyKey, in); !errors.Is(err, resource.ErrForbidden) {
				t.Fatalf("replay after panel permission revoked: %v", err)
			}
			f.assertCommitted(t, audit.API)
		})
	}
}
