//go:build !flintfast

package laravelmodel_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type importEqualityPrice struct {
	ID   int64
	SKU  string
	Note *string
}

func (importEqualityPrice) TableName() string { return "batch_prices" }

type importEqualityCase struct {
	name, column, stored, rows, code string
	creates, conflicts               int
}

func TestImportUniquePostgresColumnEquality(t *testing.T) {
	checkImportEquality(t, "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver, []importEqualityCase{
		{"citext/stored", "citext", "Alpha", "a,alpha\n", "unique_conflict", 0, 1},
		{"citext/file", "citext", "other", "a,Alpha\nb,alpha\n", "duplicate_value", 0, 2},
		{"char/stored", "char(12)", "Alpha", "a,padded\n", "unique_conflict", 0, 1},
		{"char/file", "char(12)", "other", "a,Alpha\nb,padded\n", "duplicate_value", 0, 2},
		{"icu/stored", "text COLLATE flint_import_ci", "Alpha", "a,alpha\n", "unique_conflict", 0, 1},
		{"icu/file", "text COLLATE flint_import_ci", "other", "a,Alpha\nb,alpha\n", "duplicate_value", 0, 2},
		{"icu/single", "text COLLATE flint_import_ci", "other", "a,Alpha\n", "", 1, 0},
		{"text/stored", "text", "Alpha", "a,Alpha\n", "unique_conflict", 0, 1},
		{"text/file", "text", "other", "a,Alpha\nb,Alpha\n", "duplicate_value", 0, 2},
		{"text/distinct", "text", "ALPHA", "a,Alpha\nb,alpha\nc,padded\n", "", 3, 0},
		{"text/null", "text", "", "a,clear\n", "unique_conflict", 0, 1},
	})
}

// The resource fixture can also point at a disposable MariaDB instance.
func TestImportUniqueMySQLAndMariaDBColumnEquality(t *testing.T) {
	const ci = "text CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	const binary = "text CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"
	checkImportEquality(t, "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver, []importEqualityCase{
		{"ci/stored", ci, "Alpha", "a,alpha\n", "unique_conflict", 0, 1},
		{"ci/file", ci, "other", "a,Alpha\nb,alpha\n", "duplicate_value", 0, 2},
		{"binary/distinct", binary, "ALPHA", "a,Alpha\nb,alpha\n", "", 2, 0},
	})
}

func checkImportEquality(t *testing.T, env string, driver db.Driver, cases []importEqualityCase) {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skip("Set " + env + " to a disposable database.")
	}
	c, err := laravelmodel.Compile(resource.Definition[importEqualityPrice]{
		Key: "prices", Title: "Prices", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{fields.Text("sku", "SKU", fields.Editable()), fields.Text("note", "Note", fields.Editable())},
	}, laravelmodel.Options[importEqualityPrice]{
		Scope: func(_ context.Context, q *model.Builder[importEqualityPrice]) *model.Builder[importEqualityPrice] {
			return q
		},
		Authorize: func(context.Context, resource.Operation, *importEqualityPrice) error { return nil },
		BeforeSave: func(_ context.Context, _ resource.Operation, row *importEqualityPrice) error {
			// Supply trailing spaces after CSV normalization.
			if row.Note != nil {
				switch *row.Note {
				case "padded":
					*row.Note = "Alpha "
				case "clear":
					row.Note = nil
				}
			}
			return nil
		},
		Import: laravelmodel.Import[importEqualityPrice]().Fields("sku", "note").MatchBy("sku").Unique("note").
			AllowCreate().AllowUpdate().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	importer, ok := c.(laravelmodel.Importable)
	if !ok {
		t.Fatalf("%T does not implement Importable", c)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Closing each connection also removes MySQL temporary tables.
			conn, err := db.Open(db.Config{URL: dsn}, driver)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			rollback := errors.New("rollback fixture")
			err = db.Transaction(conn.Context(t.Context()), func(ctx context.Context) error {
				if db.From(ctx).Dialect() == db.MariaDB {
					t.Log("comparing file and stored values with the MariaDB dialect")
				}
				if err := tc.preview(ctx, importer); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatalf("preview transaction: %v", err)
			}
		})
	}
}

func (tc importEqualityCase) preview(ctx context.Context, importer laravelmodel.Importable) error {
	if db.From(ctx).Dialect() == db.Postgres {
		if _, err := db.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS citext"); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `CREATE COLLATION flint_import_ci
			(provider = icu, locale = 'und-u-ks-level2', deterministic = false)`); err != nil {
			return err
		}
	}
	ddl := "CREATE TEMPORARY TABLE batch_prices (id bigint PRIMARY KEY, sku text, note " + tc.column + ")"
	if _, err := db.Exec(ctx, ddl); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "INSERT INTO batch_prices VALUES (1, 'stored', ?), (2, 'empty', NULL)", tc.stored); err != nil {
		return err
	}
	preview, err := importer.PrepareImport(ctx)
	if err != nil {
		return err
	}
	csv := "sku,note\n" + tc.rows
	p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
	if err != nil {
		return err
	}
	if p.Create != tc.creates || p.Conflicts != tc.conflicts || p.ErrorCount != tc.conflicts || len(p.Errors) != tc.conflicts {
		return fmt.Errorf("got %d creates, %d conflicts, %d errors: %+v", p.Create, p.Conflicts, p.ErrorCount, p.Errors)
	}
	for i, issue := range p.Errors {
		if issue.Number != i+2 || issue.Field != "note" || issue.Code != tc.code {
			return fmt.Errorf("unexpected conflict: %+v", issue)
		}
	}
	return nil
}
