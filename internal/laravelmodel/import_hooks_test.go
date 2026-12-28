package laravelmodel_test

import (
	"context"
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
		fields.Text("org", "Organization"), fields.Text("secret", "Secret"),
	}
	c, err := laravelmodel.Compile(def, laravelmodel.Options[exportOrder]{
		Scope: func(_ context.Context, q *model.Builder[exportOrder]) *model.Builder[exportOrder] {
			return q.WhereEq("org", "north")
		},
		Authorize: func(context.Context, resource.Operation, *exportOrder) error { return nil },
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
}
