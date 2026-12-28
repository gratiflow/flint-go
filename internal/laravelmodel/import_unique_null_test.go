package laravelmodel_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type nullOwner struct {
	ID   int64
	SKU  string
	Note *string
}

func (nullOwner) TableName() string { return "null_owners" }

type nullOwnerChecks struct {
	selects, authorize, schema, record int
	listed, checked                    map[int64]int
	denyList, hideNote                 bool
}

func (c *nullOwnerChecks) importer(t *testing.T) laravelmodel.Importable {
	t.Helper()
	compiled, err := laravelmodel.Compile(resource.Definition[nullOwner]{
		Key: "owners", Title: "Owners", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{fields.Text("sku", "SKU", fields.Editable()), fields.Text("note", "Note", fields.Editable())},
	}, laravelmodel.Options[nullOwner]{
		Scope: func(_ context.Context, q *model.Builder[nullOwner]) *model.Builder[nullOwner] { return q },
		Authorize: func(_ context.Context, op resource.Operation, row *nullOwner) error {
			c.authorize++
			if op == resource.List && row != nil && row.ID > 0 {
				c.listed[row.ID]++
				if row.ID == 1 && c.denyList {
					return resource.ErrForbidden
				}
			}
			return nil
		},
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			c.schema++
			return resource.AllFields(), nil
		},
		AuthorizeRecordFields: func(_ context.Context, row nullOwner) (resource.FieldPolicy, error) {
			c.record++
			if row.ID > 0 {
				c.checked[row.ID]++
			}
			if row.ID == 1 && c.hideNote {
				return resource.AllFields().Hide("note"), nil
			}
			return resource.AllFields(), nil
		},
		BeforeSave: func(_ context.Context, _ resource.Operation, row *nullOwner) error {
			row.Note = nil
			return nil
		},
		Import: laravelmodel.Import[nullOwner]().Fields("sku", "note").MatchBy("sku").Unique("note").
			AllowCreate().AllowUpdate().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	importer, ok := compiled.(laravelmodel.Importable)
	if !ok {
		t.Fatalf("%T does not implement Importable", compiled)
	}
	return importer
}

func TestImportUniqueAuthorizesEveryNullOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		owners, selects    int
		denyList, hideNote bool
	}{
		{"one", 1, 2, false, false},
		{"two pages", 513, 3, false, false},
		{"last owner denied", 513, 3, true, false},
		{"last owner hides note", 513, 3, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checks := nullOwnerChecks{
				listed: make(map[int64]int), checked: make(map[int64]int),
				denyList: tc.denyList, hideNote: tc.hideNote,
			}
			ctx := checks.fixture(t, tc.owners)
			preview, err := checks.importer(t).PrepareImport(ctx)
			if err != nil {
				t.Fatal(err)
			}
			const csv = "sku,note\nnew,clear\n"
			p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(csv), Size: int64(len(csv))})
			t.Logf("SELECT=%d Authorize=%d AuthorizeFields=%d AuthorizeRecordFields=%d",
				checks.selects, checks.authorize, checks.schema, checks.record)
			checks.verify(t, tc.owners, tc.selects)
			if tc.denyList || tc.hideNote {
				if !errors.Is(err, resource.ErrForbidden) || p.Conflicts != 0 || p.ErrorCount != 0 || len(p.Errors) != 0 {
					t.Fatalf("expected denial without partial results, got %+v, %v", p, err)
				}
			} else if err != nil || p.Conflicts != 1 || len(p.Errors) != 1 || p.Errors[0].Code != "unique_conflict" {
				t.Fatalf("expected one stored conflict, got %+v, %v", p, err)
			}
		})
	}
}

func (c *nullOwnerChecks) fixture(t *testing.T, owners int) context.Context {
	t.Helper()
	conn, err := db.Open(db.Config{
		URL: "sqlite::memory:", MaxConnections: 1,
		Listener: func(_ context.Context, q db.ExecutedQuery) {
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q.SQL)), "SELECT") {
				c.selects++
			}
		},
	}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := conn.Context(t.Context())
	if _, err := db.Exec(ctx, "CREATE TABLE null_owners (id INTEGER PRIMARY KEY, sku TEXT, note TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `WITH RECURSIVE ids(n) AS (
		SELECT 1 UNION ALL SELECT n + 1 FROM ids WHERE n < ?
	) INSERT INTO null_owners SELECT n, 'old-' || n, NULL FROM ids`, owners); err != nil {
		t.Fatal(err)
	}
	c.selects = 0
	return ctx
}

func (c *nullOwnerChecks) verify(t *testing.T, owners, selects int) {
	t.Helper()
	if c.selects != selects || c.schema == 0 || c.schema > selects+2 {
		t.Fatalf("expected %d SELECTs and bounded schema checks, got %d and %d", selects, c.selects, c.schema)
	}
	// ID 1 is visited last in descending key order, after the first conflict.
	for id := int64(1); id <= int64(owners); id++ {
		want := 1
		if id == 1 && c.denyList {
			want = 0
		}
		if c.listed[id] != 1 || c.checked[id] != want {
			t.Fatalf("owner %d: list checks=%d, field checks=%d, want 1 and %d", id, c.listed[id], c.checked[id], want)
		}
	}
}
