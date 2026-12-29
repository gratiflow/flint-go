package e2etest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func TestNotificationPreferenceStorage(t *testing.T) {
	t.Parallel()
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "prefs.sqlite")
			if driver != "sqlite" {
				key := "FLINT_TEST_PREFS_" + strings.ToUpper(driver) + "_URL"
				dsn = os.Getenv(key)
				if dsn == "" {
					t.Skip(key + " not set; requires a disposable database")
				}
			}
			f := newPrefFixture(t, dsn, false)
			f.client.Command("migrate --force").AssertSuccessful()
			f.post("one", "report", "telegram", 303)
			f.post("one", "report", "telegram", 303)
			f.post("two", "report", "off", 303)
			ctx := f.client.Context()
			count, err := db.Table(f.table).Count(ctx)
			if err != nil || count != 2 {
				t.Fatalf("stored %d preferences: %v", count, err)
			}
			for _, field := range []string{"email", "telegram", "address"} {
				has, err := schema.HasColumn(ctx, f.table, field)
				if err != nil || has {
					t.Fatalf("unexpected %s: %v %v", field, has, err)
				}
			}
			f.post("one", "report", "mail", 303)
			if dst, err := f.panel.Inbox().ResolvePreference(f.ctx("one"), "report"); err != nil || dst.Channel != "mail" {
				t.Fatalf("updated route: %+v %v", dst, err)
			}
			f.post("one", "report", "default", 303)
			count, err = db.Table(f.table).Count(ctx)
			if err != nil || count != 1 {
				t.Fatalf("default did not remove the override: %v %v", count, err)
			}
		})
	}
}
