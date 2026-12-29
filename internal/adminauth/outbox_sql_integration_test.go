//nolint:testpackage // Tests transactional delivery states and secret cleanup.
package adminauth

import (
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/internal/panelstore"
)

func TestOutboxActiveIndexesUseInstallationPrefix(t *testing.T) {
	forEachSecurityDB(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		_, ctx, _ := setupSecurityDB(t, Settings{}, dsn, driver)
		for _, suffix := range []string{"outbox_due", "outbox_expiry"} {
			ok, err := schema.HasIndex(ctx, panelstore.Table(ctx, AdminOutbox), panelstore.Table(ctx, suffix))
			if err != nil || !ok {
				t.Fatalf("Flint outbox index %s was not applied: %v", suffix, err)
			}
		}
	})
}
