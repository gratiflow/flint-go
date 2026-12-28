//nolint:testpackage // Verify persisted proof deadlines and credential writes.
package adminauth

import (
	"testing"
	"time"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panelstore"
)

func TestStaleRehashCannotOverwriteAccount(t *testing.T) {
	forEachSecurityDB(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		_, ctx, a := setupSecurityDB(t, Settings{}, dsn, driver)
		q := securityTableQuery(ctx, panelstore.AdminAccounts).WhereEq("id", a.ID)
		old, err := q.First[credentials](ctx)
		if err != nil {
			t.Fatal(err)
		}
		const next = "replacement-after-login"
		if err := ChangePassword(ctx, Settings{}, a, "", next, "", true); err != nil {
			t.Fatal(err)
		}
		if ok, err := replacePasswordHash(ctx, old, "stale"); ok || err != nil {
			t.Fatal("overwrote password", err)
		}
		current, ok, err := Authenticate(ctx, a.Email, next)
		if err != nil || !ok {
			t.Fatal("lost replacement", err)
		}
		stale, err := q.First[credentials](ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Update(ctx, db.Values{"deleted_at": time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		if ok, err := replacePasswordHash(ctx, stale, "stale"); ok || err != nil {
			t.Fatal("changed deleted account", err)
		}
		if _, err := Find(ctx, current.ID); !db.IsNotFound(err) {
			t.Fatal("revived account", err)
		}
	})
}
