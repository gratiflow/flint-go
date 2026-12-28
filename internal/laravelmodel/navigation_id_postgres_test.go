//go:build !flintfast

package laravelmodel_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type OptionalLookupFields struct {
	Note *string
}

type lookupItem struct {
	ID  int64
	SKU string
	*OptionalLookupFields
}

func (lookupItem) TableName() string { return "flint_lookup_items" }

func TestPostgresLookupOverflowAndOptionalUniqueField(t *testing.T) {
	dsn := os.Getenv("FLINT_TEST_RESOURCE_POSTGRES_URL")
	if dsn == "" {
		t.Skip("Set FLINT_TEST_RESOURCE_POSTGRES_URL to a disposable database.")
	}
	// Separate connections avoid cached plans for different ID types.
	open := func(t *testing.T) *db.DB {
		t.Helper()
		conn, err := db.Open(db.Config{URL: dsn}, postgres.Driver)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	c, err := laravelmodel.Compile(resource.Definition[lookupItem]{
		Key: "items", Title: "Items", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{fields.Text("sku", "SKU", fields.Editable()), fields.Text("note", "Note", fields.Editable())},
	}, laravelmodel.Options[lookupItem]{
		Scope: func(_ context.Context, q *model.Builder[lookupItem]) *model.Builder[lookupItem] {
			return q
		},
		Authorize: func(_ context.Context, op resource.Operation, row *lookupItem) error {
			// The host normalizes an empty optional group to nil.
			if op == resource.List && row != nil && row.SKU == "stored" && row.OptionalLookupFields != nil && row.Note == nil {
				row.OptionalLookupFields = nil
			}
			return nil
		},
		BeforeSave: func(_ context.Context, _ resource.Operation, row *lookupItem) error {
			if row.SKU == "remove" {
				row.OptionalLookupFields = nil
			} else {
				row.Note = nil
			}
			return nil
		},
		Import: laravelmodel.Import[lookupItem]().Fields("sku", "note").MatchBy("sku").Unique("note").
			AllowCreate().AllowUpdate().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	for typ, overflow := range map[string]string{"smallint": "32768", "integer": "2147483648"} {
		t.Run(typ, func(t *testing.T) {
			err := db.Transaction(open(t).Context(t.Context()), func(ctx context.Context) error {
				return checkPostgresNavigationOverflow(t, ctx, c, typ, overflow)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	importer := asCap[laravelmodel.Importable](t, c)
	for _, sku := range []string{"stored", "unmodified", "update", "remove-group"} {
		t.Run("optional/"+sku, func(t *testing.T) {
			err := db.Transaction(open(t).Context(t.Context()), func(ctx context.Context) error {
				return checkPostgresOptionalUniqueField(t, ctx, importer, sku)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func checkPostgresNavigationOverflow(t *testing.T, ctx context.Context, c laravelmodel.Compiled, typ, overflow string) error {
	t.Helper()
	ddl := "CREATE TEMP TABLE flint_lookup_items (id " + typ + " PRIMARY KEY, sku text, note text) ON COMMIT DROP"
	if _, err := db.Exec(ctx, ddl); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "INSERT INTO flint_lookup_items VALUES (1, 'stored', NULL)"); err != nil {
		return err
	}
	if _, err := laravelmodel.NavigationRecords(ctx, c, "", []string{"1", overflow}); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Errorf("overflow: %T %v", err, err)
	}
	rows, err := laravelmodel.NavigationRecords(ctx, c, "", []string{"1"})
	if err != nil || len(rows) != 1 {
		t.Errorf("reuse after overflow: rows=%v err=%v", rows, err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE flint_lookup_items DROP COLUMN note"); err != nil {
		return err
	}
	_, err = laravelmodel.NavigationRecords(ctx, c, "", []string{"1"})
	if err == nil || errors.Is(err, resource.ErrInvalidQuery) {
		t.Errorf("missing column: %v", err)
	}
	return nil
}

func checkPostgresOptionalUniqueField(t *testing.T, ctx context.Context, c laravelmodel.Importable, sku string) error {
	t.Helper()
	ddl := "CREATE TEMP TABLE flint_lookup_items (id bigint PRIMARY KEY, sku text, note text) ON COMMIT DROP"
	if _, err := db.Exec(ctx, ddl); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "INSERT INTO flint_lookup_items VALUES (1, ?, NULL)", sku); err != nil {
		return err
	}
	if sku == "update" {
		if _, err := db.Exec(ctx, "INSERT INTO flint_lookup_items VALUES (2, 'a', 'original')"); err != nil {
			return err
		}
	}
	preview, err := c.PrepareImport(ctx)
	if err != nil {
		return err
	}
	csv := "sku,note\na,clear\n"
	if sku == "remove-group" {
		csv = "sku,note\nremove,clear\n"
	}
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil {
		return err
	}
	if p.Conflicts != 1 || len(p.Errors) != 1 || p.Errors[0].Code != "unique_conflict" {
		t.Errorf("preview=%+v", p)
	}
	return nil
}
