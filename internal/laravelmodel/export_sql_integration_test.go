package laravelmodel_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

func TestExportFilteredOrders(t *testing.T) {
	resourceDatabases(t, checkFilteredOrders)
}

func TestExportMatchesExactStringKeys(t *testing.T) {
	resourceDatabases(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		conn, err := db.Open(db.Config{URL: dsn, MaxConnections: 1}, driver)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		ctx := conn.Context(t.Context())
		key := "VARCHAR(128)"
		if conn.Dialect() == db.SQLite {
			key += " COLLATE NOCASE"
		}
		if _, err := db.Exec(ctx, "CREATE TEMPORARY TABLE initial_teams (id "+key+" PRIMARY KEY, active BOOLEAN)"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "INSERT INTO initial_teams VALUES ('ABC', TRUE), ('XYZ', FALSE)"); err != nil {
			t.Fatal(err)
		}
		c := teamExport(t)
		selection := laravelmodel.ExportSelection{RecordIDs: []string{"abc", "XYZ"}}
		var output bytes.Buffer
		n, err := c.Export(ctx, resource.Query{}, selection, excel.CSV, "", &output, 10)
		if err != nil || n != 1 || output.String() != "active\nFALSE\n" {
			t.Fatalf("expected exact matches even without a key column, got %d rows %q, %v", n, output.String(), err)
		}
	})
}

func TestExportInvalidPostgresUUIDPreservesTransaction(t *testing.T) {
	t.Parallel()
	ctx, id := postgresTeamFixture(t)
	c := teamExport(t)
	check := func(ctx context.Context) error {
		selection := laravelmodel.ExportSelection{RecordIDs: []string{"not-a-uuid"}}
		_, err := c.Export(ctx, resource.Query{}, selection, excel.CSV, "", io.Discard, 10)
		if !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("invalid UUID: %v", err)
		}
		selection.RecordIDs = []string{id}
		n, err := c.Export(ctx, resource.Query{}, selection, excel.CSV, "", io.Discard, 10)
		if err == nil && n != 1 {
			t.Errorf("exported %d rows after an invalid UUID, want 1", n)
		}
		return err
	}
	if err := check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(ctx, check); err != nil {
		t.Fatal(err)
	}
}

func TestExportPostgresNarrowIDPreservesTransaction(t *testing.T) {
	t.Parallel()
	ctx, _ := postgresTeamFixture(t)
	const create = "CREATE TEMP TABLE export_orders (id INTEGER PRIMARY KEY, org TEXT, status TEXT, " +
		"total BIGINT, secret TEXT, revision BIGINT, deleted_at TIMESTAMP)"
	if _, err := db.Exec(ctx, create); err != nil {
		t.Fatal(err)
	}
	def, opts := exportDefinition()
	opts.Export.Authorize(func(context.Context) error { return nil })
	compiled, err := laravelmodel.Compile(def, opts)
	if err != nil {
		t.Fatal(err)
	}
	c := asCap[laravelmodel.Exportable](t, compiled)
	err = db.Transaction(ctx, func(tx context.Context) error {
		selection := laravelmodel.ExportSelection{RecordIDs: []string{"2147483648"}}
		_, err := c.Export(tx, resource.Query{}, selection, excel.CSV, "", io.Discard, 10)
		if !errors.Is(err, resource.ErrInvalidQuery) {
			t.Errorf("overflowing int4: %v", err)
		}
		_, err = db.Table("export_orders").Count(tx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
