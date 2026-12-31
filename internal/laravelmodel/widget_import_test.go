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

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func widgetImportSource(t *testing.T, denied *bool) (context.Context, laravelmodel.Compiled) {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx, _ := journalFixture(t, panel.WithPrincipal(client.Context(), panel.Principal{Namespace: "staff", Subject: "2"}))
	ctx = importing.WithScope(ctx, "team/2")
	if err := importing.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	const schema = "CREATE TABLE queued_items (id INTEGER PRIMARY KEY, name TEXT UNIQUE, label TEXT, revision INTEGER)"
	if _, err := db.Exec(ctx, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO queued_items VALUES (1,'First','draft',1),(2,'Second','live',1)"); err != nil {
		t.Fatal(err)
	}
	source, err := laravelmodel.Compile(resource.Definition[queuedItem]{
		Key: "items", Title: "Items", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Text("name", "Name", fields.Editable()),
			fields.Text("label", "Label", fields.Editable(), fields.Filterable()),
		},
	}, laravelmodel.Options[queuedItem]{
		Scope: func(_ context.Context, q *model.Builder[queuedItem]) *model.Builder[queuedItem] { return q },
		Authorize: func(_ context.Context, op resource.Operation, row *queuedItem) error {
			if *denied && op == resource.List && row != nil && row.ID == 1 {
				return resource.ErrForbidden
			}
			return nil
		},
		History: laravelmodel.History[queuedItem]().Fields("name", "label"),
		Import: laravelmodel.Import[queuedItem]().Fields("name", "label").MatchBy("name").
			AllowCreate().AllowUpdate().AllowApply().AllowQueue().
			Authorize(func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, source
}

func TestWidgetImportMembership(t *testing.T) {
	t.Parallel()
	denied := false
	ctx, source := widgetImportSource(t, &denied)
	cfg := laravelmodel.WidgetConfig{
		PageID: "desk", WidgetKey: "draft", Resource: "items",
		Required: []crud.Argument{crud.Key[string]("label").Set("draft")},
	}
	local, w, err := laravelmodel.BindWidget(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	imp := asCap[laravelmodel.Importable](t, local)
	preview, err := imp.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	input := func(csv string) importing.Request {
		csv = "name,label\n" + csv + "\n"
		return importing.Request{Reader: strings.NewReader(csv), Size: int64(len(csv)), Format: excel.CSV}
	}
	if out, err := preview(input("Second,draft")); !errors.Is(err, resource.ErrForbidden) || out.Confirmation != "" {
		t.Fatalf("foreign record: %+v %v", out, err)
	}
	req := input("First,live\nThird,live")
	result, err := preview(req)
	if err != nil || result.Confirmation == "" || result.Update != 1 || result.Create != 1 {
		t.Fatalf("preview: %+v %v", result, err)
	}
	req.Mapping = result.Mapping
	in := importing.ApplyRequest{Request: req, Confirmation: result.Confirmation}
	elsewhere, err := asCap[laravelmodel.Importable](t, source).PrepareImportApply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = elsewhere(in); !errors.Is(err, importing.ErrStale) {
		t.Fatalf("unbound proof: %v", err)
	}
	applyCtx, committed := laravelmodel.ObserveWidgetCommit(w.Context(ctx))
	apply, err := imp.PrepareImportApply(applyCtx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "UPDATE queued_items SET label='live' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = apply(in); err == nil || committed() {
		t.Fatal("applied after leaving widget")
	}
	if _, err = db.Exec(ctx, "UPDATE queued_items SET label='draft' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	report, err := apply(in)
	if err != nil || report.Updated != 1 || report.Created != 1 || !committed() {
		t.Fatalf("commit: %+v %v", report, err)
	}
	checkWidgetImportReceipt(t, ctx, imp, in, &denied)
}

func checkWidgetImportReceipt(
	t *testing.T, ctx context.Context, imp laravelmodel.Importable, in importing.ApplyRequest, denied *bool,
) {
	t.Helper()
	replayCtx, changed := laravelmodel.ObserveWidgetCommit(ctx)
	replay, err := imp.PrepareImportApply(replayCtx)
	if err != nil {
		t.Fatal(err)
	}
	read := func(in importing.ApplyRequest) (importing.Report, error) { return imp.ReadImportReport(replayCtx, in) }
	verify := func(want error) {
		t.Helper()
		for _, fn := range []func(importing.ApplyRequest) (importing.Report, error){replay, read} {
			got, err := fn(in)
			if !errors.Is(err, want) || changed() || want == nil && (got.Updated != 1 || got.Created != 1) ||
				want != nil && got.Total != 0 {
				t.Fatalf("replayed receipt: %+v, error %v (want %v), changed %v", got, err, want, changed())
			}
		}
	}
	verify(nil)
	*denied = true
	verify(resource.ErrForbidden)
	*denied = false
	rows, err := model.Query[queuedItem]().OrderBy("id").Get(ctx)
	if err != nil || len(rows) != 3 || rows[0].Revision != 2 || rows[1].Revision != 1 || rows[2].Label != "live" {
		t.Fatalf("stored: %+v %v", rows, err)
	}
	if _, err = db.Exec(ctx, "UPDATE queued_items SET revision=revision+1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	verify(importing.ErrStale)
}
