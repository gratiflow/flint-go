package laravelmodel_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestImportPreservesServerOwnedFieldsFromBeforeSave(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx, journal := journalFixture(t, panel.WithPrincipal(app.Context(), panel.Principal{Namespace: "staff", Subject: "2"}))
	if err := importing.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE TABLE export_orders (
		id INTEGER PRIMARY KEY, status TEXT UNIQUE, total INTEGER, org TEXT, secret TEXT, revision INTEGER, deleted_at DATETIME
	)`); err != nil {
		t.Fatal(err)
	}
	def, _ := exportDefinition()
	def.Fields = []resource.Field{
		fields.Text("status", "Status", fields.Editable()), fields.Integer("total", "Total", fields.Editable()),
		fields.Text("org", "Organization", fields.Editable()), fields.Text("secret", "Secret"),
	}
	hideTotal := false
	c, err := laravelmodel.Compile(def, laravelmodel.Options[exportOrder]{
		Scope: func(_ context.Context, q *model.Builder[exportOrder]) *model.Builder[exportOrder] {
			return q.WhereEq("org", "north")
		},
		Authorize: func(context.Context, resource.Operation, *exportOrder) error { return nil },
		AuthorizeRecordFields: func(context.Context, exportOrder) (resource.FieldPolicy, error) {
			if hideTotal {
				return resource.AllFields().Hide("org", "total"), nil
			}
			return resource.AllFields().Hide("org"), nil
		},
		BeforeSave: func(_ context.Context, op resource.Operation, row *exportOrder) error {
			row.Org, row.Secret = "north", "server-"+string(op)
			return nil
		},
		History: laravelmodel.History[exportOrder]().Fields("status", "total"),
		Import: laravelmodel.Import[exportOrder]().Fields("status", "total").MatchBy("status").
			AllowCreate().AllowUpdate().AllowApply().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	imp := asCap[laravelmodel.Importable](t, c)
	preview, err := imp.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	apply, err := imp.PrepareImportApply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, total := range []string{"1", "2"} {
		data := "status,total,org,secret\nOpen," + total + ",south,client\n"
		req := importing.Request{Reader: strings.NewReader(data), Size: int64(len(data)), Format: excel.CSV}
		p, err := preview(req)
		if err != nil || p.Confirmation == "" || len(p.Mapping) != 2 {
			t.Fatalf("preview %d: %+v, %v", i, p, err)
		}
		report, err := apply(importing.ApplyRequest{Request: req, Confirmation: p.Confirmation})
		if err != nil || report.Created != 1-i || report.Updated != i {
			t.Fatalf("apply %d: %+v, %v", i, report, err)
		}
		app.AssertDatabaseHas("export_orders", db.Values{
			"org": "north", "secret": []string{"server-create", "server-update"}[i], "revision": i + 1, "total": i + 1,
		})
	}
	historyEvents(t, ctx, journal, 2)
	hideTotal = true
	for _, input := range []string{"Open,2", "Open,3", "Closed,3"} {
		data := "status,total\n" + input + "\n"
		p, err := preview(importing.Request{Reader: strings.NewReader(data), Size: int64(len(data)), Format: excel.CSV})
		if err != nil || p.Confirmation != "" || p.Invalid != 1 {
			t.Fatalf("hidden input: invalid=%d confirmation=%t err=%v", p.Invalid, p.Confirmation != "", err)
		}
	}
}

func TestImportUpdateIsolatesBeforeSavePointerMutation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, want string }{{"x", "x!"}, {"old", "old!"}} {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			checkImportHookUpdate(t, tc.input, tc.want)
		})
	}
}

func checkImportHookUpdate(t *testing.T, input, want string) {
	t.Helper()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx, journal := journalFixture(t, panel.WithPrincipal(app.Context(), panel.Principal{Namespace: "staff", Subject: "2"}))
	if err := importing.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	setupBatchPriceTable(t, ctx)
	for _, item := range []struct{ sku, note string }{{"target", "old"}, {"reserved", "x!!"}} {
		row := batchPrice{SKU: item.sku, Note: &item.note, Revision: 1, EffDate: defaultEffDate(), Rate: mustRate("1.00")}
		if err := model.Create(ctx, &row); err != nil {
			t.Fatal(err)
		}
	}
	c, err := laravelmodel.Compile(resource.Definition[batchPrice]{
		Key: "prices", Title: "Prices", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Text("sku", "SKU", fields.Editable()), fields.Text("note", "Note", fields.Editable()),
			fields.Integer("price", "Price", fields.Editable()),
		},
	}, laravelmodel.Options[batchPrice]{
		Scope:     func(_ context.Context, q *model.Builder[batchPrice]) *model.Builder[batchPrice] { return q },
		Authorize: func(context.Context, resource.Operation, *batchPrice) error { return nil },
		BeforeSave: func(_ context.Context, op resource.Operation, row *batchPrice) error {
			if op == resource.Update && row.Note != nil {
				*row.Note += "!"
			}
			return nil
		},
		History: laravelmodel.History[batchPrice]().Fields("note"),
		Import: laravelmodel.Import[batchPrice]().Fields("sku", "note", "price").MatchBy("sku").Unique("note").
			AllowUpdate().AllowApply().Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	imp := asCap[laravelmodel.Importable](t, c)
	preview, err := imp.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	apply, err := imp.PrepareImportApply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := "sku,note,price\ntarget," + input + ",20\n"
	req := importing.Request{Format: excel.CSV, Reader: strings.NewReader(data), Size: int64(len(data))}
	p, err := preview(req)
	if err != nil || p.Update != 1 || p.Confirmation == "" {
		t.Fatalf("preview: updates=%d errors=%v err=%v", p.Update, p.Errors, err)
	}
	app.AssertDatabaseHas("batch_prices", db.Values{"sku": "target", "note": "old", "revision": 1})
	report, err := apply(importing.ApplyRequest{Request: req, Confirmation: p.Confirmation})
	if err != nil || report.Updated != 1 {
		t.Fatalf("apply: updated=%d errors=%v err=%v", report.Updated, report.Errors, err)
	}
	app.AssertDatabaseHas("batch_prices", db.Values{"sku": "target", "note": want, "price": 20, "revision": 2})
	app.AssertDatabaseHas("batch_prices", db.Values{"sku": "reserved", "note": "x!!", "revision": 1})
	event := historyEvents(t, ctx, journal, 1)[0]
	if event.Before["note"] != "old" || event.After["note"] != want {
		t.Fatalf("unexpected note history: before=%v after=%v", event.Before, event.After)
	}
}

func TestImportMatchProjectionRequiresRowVisibility(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx, _ := journalFixture(t, panel.WithPrincipal(app.Context(), panel.Principal{Namespace: "staff", Subject: "2"}))
	if err := importing.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE TABLE keyed_products (id INTEGER PRIMARY KEY, name TEXT, sku TEXT UNIQUE, revision INTEGER)",
		"CREATE TABLE import_details (id INTEGER PRIMARY KEY, product_id INTEGER, sku TEXT)",
		"INSERT INTO keyed_products VALUES (1,'Old','ABC',1)",
		"INSERT INTO import_details VALUES (1,1,'ABC')",
	} {
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	hidden := true
	def := resource.Definition[keyedProduct]{
		Key: "catalog", Title: "Catalog", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{fields.Text("name", "Name", fields.Editable()), fields.Text("detail.sku", "SKU")},
	}
	c, err := laravelmodel.Compile(def, laravelmodel.Options[keyedProduct]{
		Scope:     func(_ context.Context, q *model.Builder[keyedProduct]) *model.Builder[keyedProduct] { return q },
		Authorize: func(context.Context, resource.Operation, *keyedProduct) error { return nil },
		AuthorizeRecordFields: func(context.Context, keyedProduct) (resource.FieldPolicy, error) {
			if hidden {
				return resource.AllFields().Hide("detail.sku"), nil
			}
			return resource.AllFields(), nil
		},
		Import: laravelmodel.Import[keyedProduct]().Fields("name", "sku").MatchField("sku", "detail.sku").
			MatchBy("sku").CreateMatchField("sku", "sku").AllowCreate().AllowUpdate().AllowApply().
			Authorize(func(context.Context) error { return nil }),
		History: laravelmodel.History[keyedProduct]().Fields("name"),
	})
	if err != nil {
		t.Fatal(err)
	}
	imp := asCap[laravelmodel.Importable](t, c)
	preview, err := imp.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	apply, err := imp.PrepareImportApply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const data = "name,sku\nNew,ABC\n"
	req := importing.Request{Format: excel.CSV, Reader: strings.NewReader(data), Size: int64(len(data))}
	for _, input := range []string{data, "name,sku\nNew,XYZ\n"} {
		p, err := preview(importing.Request{Format: excel.CSV, Reader: strings.NewReader(input), Size: int64(len(input))})
		if err != nil || p.Invalid != 1 || p.Confirmation != "" {
			t.Fatalf("hidden match: invalid=%d confirmation=%t err=%v", p.Invalid, p.Confirmation != "", err)
		}
	}
	hidden = false
	p, err := preview(req)
	if err != nil || p.Update != 1 || p.Confirmation == "" {
		t.Fatalf("visible match: updates=%d, errors=%v err=%v", p.Update, p.Errors, err)
	}
	confirmed := importing.ApplyRequest{Request: req, Confirmation: p.Confirmation}
	if report, err := apply(confirmed); err != nil || report.Updated != 1 {
		t.Fatalf("apply: updated=%d err=%v", report.Updated, err)
	}
	hidden = true
	if _, err := apply(confirmed); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("hidden replay: %v", err)
	}
}
