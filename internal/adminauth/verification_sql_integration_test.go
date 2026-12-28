//nolint:testpackage // Exercise a pre-upgrade catalogue and the migration directly.
package adminauth

import (
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panelstore"
)

func TestVerificationMigrationAndModes(t *testing.T) {
	if (Settings{EmailVerification: EmailNew}).Validate("https://example.test") == nil {
		t.Fatal("missing delivery accepted")
	}
	forEachSecurityDB(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		_, ctx, a := setupSecurityDB(t, Settings{}, dsn, driver)
		table := panelstore.Table(ctx, panelstore.AdminAccounts)
		for _, field := range []string{emailRequiredField, verifiedEmailField} {
			if _, err := db.Exec(ctx, "ALTER TABLE "+table+" DROP COLUMN "+field); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := migrateVerification(ctx); err != nil {
				t.Fatal(err)
			}
		}
		checkModes(t, ctx, a)
	})
}
