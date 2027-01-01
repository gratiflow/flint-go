package main_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/web/testdata/catalog"
)

// The installable catalog checks only the host's business connection. Its
// diagnostics must also work before the host has finished running migrations.
func TestCatalogExtensionDiagnostics(t *testing.T) {
	t.Parallel()
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	type item struct{ ID int64 }
	module := catalog.Module(catalog.Config[item, item]{Connection: conn})
	check := func(ctx context.Context, products, suppliers string) {
		t.Helper()
		checks := module.DoctorChecks(ctx, true)
		if len(checks) != 2 || checks[0].ID != "catalog.products" || checks[0].Status != products ||
			checks[1].ID != "catalog.suppliers" || checks[1].Status != suppliers {
			t.Fatalf("unexpected diagnostics: %+v", checks)
		}
	}
	check(t.Context(), "fail", "fail")
	for i, statement := range []string{
		"CREATE TABLE products (id INTEGER, sku TEXT, title TEXT, tags TEXT, price INTEGER, published BOOLEAN, revision INTEGER)",
		"CREATE TABLE suppliers (id INTEGER, vendor_code TEXT)",
		"ALTER TABLE suppliers ADD COLUMN revision INTEGER",
	} {
		if _, err := conn.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
		check(t.Context(), "ok", []string{"fail", "fail", "ok"}[i])
	}
	if len(module.Settings) != 1 || module.Settings[0].PanelPath != "/catalog-desk" ||
		module.Settings[0].Group != flint.SettingProject {
		t.Fatalf("missing panel-relative setting: %+v", module.Settings)
	}
}
