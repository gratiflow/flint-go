package laravelmodel_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type actionInvoice struct {
	ID       int64
	Team     string
	Settled  bool
	Revision int64
}

const settlePermission = "invoices.settle"

// Settling is restricted to the original team, with or without global editing.
type invoiceDecision struct{ withoutUpdate bool }

func (d invoiceDecision) Grants(_ context.Context, key string) ([]rbac.ScopeRef, error) {
	if d.withoutUpdate && key == "resource.invoices.update" {
		return nil, nil
	}
	if key == settlePermission {
		return []rbac.ScopeRef{{Kind: "team", ID: "first"}}, nil
	}
	return []rbac.ScopeRef{{}}, nil
}

func (d invoiceDecision) Check(_ context.Context, key string, scopes ...rbac.ScopeRef) error {
	if d.withoutUpdate && key == "resource.invoices.update" {
		return resource.ErrForbidden
	}
	if key == settlePermission && (len(scopes) != 1 || scopes[0].ID != "first") {
		return resource.ErrForbidden
	}
	return nil
}

func TestRecordActionChecksStoredScope(t *testing.T) {
	for _, key := range []string{"settle", "settle-only"} {
		t.Run(key+"/database trigger", func(t *testing.T) { checkStoredScope(t, key, true) })
		t.Run(key+"/after write hook", func(t *testing.T) { checkStoredScope(t, key, false) })
	}
}

func checkStoredScope(t *testing.T, key string, beforeHook bool) {
	t.Helper()
	ctx := accesscheck.Bind(relationDB(t).Context(t.Context()), invoiceDecision{withoutUpdate: key == "settle-only"})
	queries := []string{
		"CREATE TABLE action_invoices (id INTEGER PRIMARY KEY, team TEXT, settled BOOLEAN, revision INTEGER)",
		"INSERT INTO action_invoices VALUES (1, 'first', 0, 1), (2, 'first', 0, 1)",
	}
	const move = "UPDATE action_invoices SET team = 'second' WHERE id = 2"
	if beforeHook {
		queries = append(queries,
			"CREATE TRIGGER route AFTER UPDATE OF settled ON action_invoices WHEN NEW.id = 2 BEGIN "+move+"; END")
	}
	for _, sql := range queries {
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	var hooks int
	compiled := invoiceActions(t, func(tx context.Context, _ resource.Operation, invoice actionInvoice) error {
		hooks++
		if invoice.ID == 2 && !beforeHook {
			_, err := db.Exec(tx, move)
			return err
		}
		return nil
	})
	req := laravelmodel.ActionRequest{
		Key: key, Bulk: true, Confirmed: true,
		Records: []resource.RevisionedID{{ID: "1", Revision: "1"}, {ID: "2", Revision: "1"}},
	}
	actions := asCap[laravelmodel.ActionExecutable](t, compiled)
	out, err := actions.ExecuteAction(ctx, req)
	if !errors.Is(err, resource.ErrForbidden) || out.Changed != 0 || len(out.Records) != 0 {
		t.Fatalf("expected rollback on denied settlement scope, got %+v, %v", out, err)
	}
	if beforeHook && hooks != 1 || !beforeHook && hooks != 2 {
		t.Fatalf("unexpected number of write hooks: %d", hooks)
	}
	for _, id := range []int64{1, 2} {
		row, err := model.Query[actionInvoice]().Find(ctx, id)
		if err != nil || row.Settled || row.Team != "first" || row.Revision != 1 {
			t.Fatalf("unexpected stored invoice: %+v, %v", row, err)
		}
	}
	// Retry the in-scope invoice alone. The extra permission by itself
	// must not grant the ordinary action to a principal without Update.
	req.Records = req.Records[:1]
	if key == "settle-only" {
		ordinary := req
		ordinary.Key = "settle"
		if _, err := actions.ExecuteAction(ctx, ordinary); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("ordinary action without Update: %v", err)
		}
	}
	if out, err := actions.ExecuteAction(ctx, req); err != nil || out.Changed != 1 {
		t.Fatalf("retry in original scope: %+v, %v", out, err)
	}
}

func invoiceActions(t *testing.T, hook func(context.Context, resource.Operation, actionInvoice) error) laravelmodel.Compiled {
	t.Helper()
	allow := func(context.Context, actionInvoice) error { return nil }
	settle := func(context.Context, actionInvoice) (map[string]any, error) {
		return map[string]any{"settled": true}, nil
	}
	compiled, err := laravelmodel.Compile(resource.Definition[actionInvoice]{
		Key: "invoices", Title: "Invoices", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{fields.Boolean("settled", "Settled")},
	}, laravelmodel.Options[actionInvoice]{
		Scope:     func(_ context.Context, q *model.Builder[actionInvoice]) *model.Builder[actionInvoice] { return q },
		Authorize: func(context.Context, resource.Operation, *actionInvoice) error { return nil },
		AccessScopes: func(_ context.Context, row actionInvoice) ([]rbac.ScopeRef, error) {
			return []rbac.ScopeRef{{Kind: "team", ID: row.Team}}, nil
		},
		AccessScopeQuery: func(context.Context, []rbac.ScopeRef) (*db.Query, error) { return nil, resource.ErrForbidden },
		Actions: []laravelmodel.RecordAction[actionInvoice]{
			laravelmodel.Action[actionInvoice]("settle", "Settle").Permission(settlePermission).
				Authorize(allow).AllowBulk().Writes("settled").Handle(settle),
			laravelmodel.Action[actionInvoice]("settle-only", "Settle only").Permission(settlePermission).
				AuthorizeIndependently(allow).AllowBulk().Writes("settled").Handle(settle),
		},
		AfterWrite: hook,
	})
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}
