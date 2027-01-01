package main_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/web/testdata/catalog"
)

func catalogSQLite(t *testing.T) *db.DB {
	t.Helper()
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func checkCatalog(t *testing.T, ctx context.Context, module flint.Module, products, suppliers string) {
	t.Helper()
	checks := module.DoctorChecks(ctx, true)
	if len(checks) != 2 || checks[0].ID != "catalog.products" || checks[0].Status != products ||
		checks[1].ID != "catalog.suppliers" || checks[1].Status != suppliers {
		t.Fatalf("want products=%s suppliers=%s, got %+v", products, suppliers, checks)
	}
}

// The installable catalog checks only the host's business connection. Its
// diagnostics must also work before the host has finished running migrations.
func TestCatalogExtensionDiagnostics(t *testing.T) {
	t.Parallel()
	ctx := catalogSQLite(t).Context(t.Context())
	conn := catalogSQLite(t)
	type product struct {
		ID      int64
		Enabled bool `db:"active,default"`
	}
	type supplier struct {
		ID     int64
		Active bool `db:",default"`
	}
	module := catalog.Module(catalog.Config[product, supplier]{
		Connection:    conn,
		ProductScope:  func(q *model.Builder[product]) *model.Builder[product] { return q.WhereEq("active", true) },
		SupplierScope: func(q *model.Builder[supplier]) *model.Builder[supplier] { return q.WhereEq("active", true) },
	})
	checkCatalog(t, ctx, module, "fail", "fail")
	for _, step := range []struct{ sql, products, suppliers string }{
		{`CREATE TABLE products (id INTEGER, "SKU" TEXT, title TEXT, tags TEXT,
			price INTEGER, published BOOLEAN, revision INTEGER)`, "fail", "fail"},
		{"CREATE TABLE suppliers (id INTEGER, vendor_code TEXT, revision INTEGER)", "fail", "fail"},
		{"ALTER TABLE products ADD COLUMN active BOOLEAN", "ok", "fail"},
		{"ALTER TABLE suppliers ADD COLUMN active BOOLEAN", "ok", "ok"},
		{"ALTER TABLE suppliers DROP COLUMN revision", "ok", "fail"},
		{"ALTER TABLE suppliers ADD COLUMN revision INTEGER", "ok", "ok"},
		{"ALTER TABLE products RENAME TO old_products", "fail", "ok"},
		{"CREATE VIEW products AS SELECT * FROM old_products", "fail", "ok"},
	} {
		if _, err := conn.Exec(ctx, step.sql); err != nil {
			t.Fatal(err)
		}
		checkCatalog(t, ctx, module, step.products, step.suppliers)
	}
	if len(module.Settings) != 1 || module.Settings[0].PanelPath != "/catalog-desk" ||
		module.Settings[0].Group != flint.SettingProject {
		t.Fatalf("missing panel-relative setting: %+v", module.Settings)
	}
}

// Return just PostgreSQL's table and column metadata without starting a server.
type catalogPostgres struct {
	db.Driver
	metadata catalogMetadata
}

func (d catalogPostgres) Open(db.Config) (*sql.DB, db.Dialect, error) {
	return sql.OpenDB(d.metadata), db.Postgres, nil
}

type catalogMetadata struct {
	driver.Connector
	driver.Conn
	products, suppliers catalogRows
}

func (c catalogMetadata) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (catalogMetadata) Close() error                                   { return nil }

func (c catalogMetadata) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	var rows catalogRows
	switch {
	case strings.Contains(query, "information_schema.tables"):
		rows = catalogRows{int64(1)}
	case strings.Contains(query, "pg_attribute") && len(args) == 1 && args[0].Value == `"products"`:
		rows = c.products
	case strings.Contains(query, "pg_attribute") && len(args) == 1 && args[0].Value == `"suppliers"`:
		rows = c.suppliers
	default:
		return nil, fmt.Errorf("unexpected catalog query: %s", query)
	}
	return &rows, nil
}

type catalogRows []driver.Value

func (*catalogRows) Columns() []string { return []string{"name"} }
func (*catalogRows) Close() error      { return nil }
func (r *catalogRows) Next(dst []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	dst[0], *r = (*r)[0], (*r)[1:]
	return nil
}

func TestCatalogExtensionDiagnosticsPostgres(t *testing.T) {
	metadata := catalogMetadata{
		products:  catalogRows{"id", "sku", "title", "tags", "price", "published", "revision"},
		suppliers: catalogRows{"id", "vendor_code", "revision"},
	}
	conn, err := db.Open(db.Config{URL: "postgres://catalog"}, catalogPostgres{Driver: postgres.Driver, metadata: metadata})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := catalogSQLite(t).Context(t.Context())
	// A host with no active mapping does not need the example hosts' scope columns.
	type item struct{ ID int64 }
	module := catalog.Module(catalog.Config[item, item]{Connection: conn})
	checkCatalog(t, ctx, module, "ok", "ok")
	for _, tc := range []struct {
		table, products, suppliers string
		columns                    catalogRows
	}{
		{"products", "fail", "ok", metadata.products},
		{"suppliers", "ok", "fail", metadata.suppliers},
	} {
		for i, column := range tc.columns {
			t.Run(fmt.Sprintf("%s/%s", tc.table, column), func(t *testing.T) {
				tc.columns[i] = strings.ToUpper(fmt.Sprint(column))
				defer func() { tc.columns[i] = column }()
				checkCatalog(t, ctx, module, tc.products, tc.suppliers)
			})
		}
	}
}
