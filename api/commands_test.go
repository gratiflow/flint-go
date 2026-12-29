package api_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
)

const (
	commandPath   = "/api/workspace/"
	selectionPath = commandPath + "-/"
)

func commands(eps ...api.Endpoint) api.Config {
	cfg := articleAPI()
	cfg.Publications = cfg.Publications[1:]
	p := &cfg.Publications[0]
	p.Endpoints = eps
	p.List = nil
	p.Update = nil
	p.Create = nil
	p.Delete = false
	p.Guest = nil
	p.PageSize = 0
	return cfg
}

func withApproval(hits *atomic.Int32) flint.Registration {
	res := articles()
	policy := func(_ context.Context, row article) error {
		if row.ID == 4 {
			return resource.ErrForbidden
		}
		return nil
	}
	handle := func(context.Context, article) (map[string]any, error) {
		hits.Add(1)
		return map[string]any{"status": "active"}, nil
	}
	res.Actions = []flint.RecordAction[article]{
		flint.Action[article]("approve", "Approve").AllowBulk().Authorize(policy).Writes("status").Handle(handle),
		flint.Action[article]("review", "Review").Authorize(policy).Writes("note").
			Handle(func(context.Context, article) (map[string]any, error) {
				hits.Add(1)
				return map[string]any{"note": "checked"}, nil
			}),
	}
	return flint.Model(res)
}

func batch(ids ...string) map[string]any {
	records := make([]resource.RevisionedID, 0, len(ids))
	for _, id := range ids {
		records = append(records, resource.RevisionedID{ID: id, Revision: "1"})
	}
	return map[string]any{"records": records, "confirmed": true}
}

func TestActionPolicyBeforeExecution(t *testing.T) {
	var hits atomic.Int32
	cfg := commands(
		api.Endpoint{Kind: api.Action, Key: "approve", Fields: []string{"status"}},
		api.Endpoint{Kind: api.BulkAction, Key: "approve", Fields: []string{"status"}},
		api.Endpoint{Kind: api.Action, Key: "review", Fields: []string{"note"}},
	)
	cfg.Resources[0] = withApproval(&hits)
	app := newApp(t, cfg)
	row := commandPath + "2/-/action.approve"
	many := selectionPath + "bulk-action.approve"
	call := map[string]any{"revision": "1"}
	app.PostJSON(row, call).AssertUnauthorized()
	app.WithToken("bob").PostJSON(row, call).AssertForbidden()
	alice := app.WithToken("alice")
	alice.PostJSON(commandPath+"1/-/action.review", call).AssertForbidden()
	alice.PostJSON(commandPath+"2/-/action.unknown", call).AssertNotFound()
	alice.PostJSON(many, batch("2", "4")).AssertForbidden()
	alice.PostJSON(many, batch("2", "3")).AssertNotFound()
	alice.PostJSON(many, batch("2", "2")).AssertBadRequest()
	alice.PostJSON(many, map[string]any{"records": batch("2")["records"]}).AssertUnprocessable()
	if hits.Load() != 0 {
		t.Fatal("invoked action for a rejected request")
	}
	alice.PostJSON(row, call).AssertOK().AssertJSONPath("records.0.revision", "2").AssertDontSee("note")
	alice.PostJSON(row, call).AssertConflict()
	if hits.Load() != 1 {
		t.Fatal("replayed action")
	}
	alice.PostJSON(many, batch("1")).AssertOK()
}

func TestIndependentActionWithoutUpdate(t *testing.T) {
	t.Parallel()
	cfg := commands(api.Endpoint{Kind: api.Action, Key: "review", Fields: []string{"note"}})
	cfg.Publications[0].Update = []string{"note"}
	res := articles()
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.Update || (op == resource.List && row != nil && row.ID == 4) {
			return resource.ErrForbidden
		}
		return nil
	}
	var hits atomic.Int32
	res.Actions = []flint.RecordAction[article]{
		flint.Action[article]("review", "Review").
			AuthorizeIndependently(func(context.Context, article) error { return nil }).
			Writes("note").Handle(func(context.Context, article) (map[string]any, error) {
			hits.Add(1)
			return map[string]any{"note": "checked"}, nil
		}),
	}
	cfg.Resources[0] = flint.Model(res)
	alice := newApp(t, cfg).WithToken("alice")
	const review = "/-/action.review"
	call := map[string]string{"revision": "1"}
	alice.PatchJSON(commandPath+"2", map[string]any{"revision": "1", "values": map[string]string{"note": "edit"}}).AssertForbidden()
	alice.PostJSON(commandPath+"1"+review, call).AssertForbidden() // Hidden note.
	alice.PostJSON(commandPath+"3"+review, call).AssertNotFound()  // Outside the owner scope.
	alice.PostJSON(commandPath+"4"+review, call).AssertForbidden() // List denied for this row.
	alice.PostJSON(commandPath+"2"+review, call).AssertOK().AssertJSONPath("records.0.revision", "2")
	alice.PostJSON(commandPath+"2"+review, call).AssertConflict()
	alice.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("data.note", "checked").AssertJSONPath("revision", "2")
	if n := hits.Load(); n != 1 {
		t.Fatalf("review handler ran %d times", n)
	}
}

func TestBulkActionLocksSelectionOnceBeforeHandlers(t *testing.T) {
	t.Parallel()
	var hits, reads atomic.Int32
	cfg := commands(api.Endpoint{Kind: api.BulkAction, Key: "approve", Fields: []string{"status"}})
	cfg.Resources[0] = withApproval(&hits)
	app := newAppWithHooks(t, cfg, nil, func(_ context.Context, q db.ExecutedQuery) {
		if sql := strings.ToLower(q.SQL); strings.HasPrefix(sql, "select") && strings.Contains(sql, "articles") {
			reads.Add(1)
		}
	})
	reads.Store(0)
	app.WithToken("alice").PostJSON(selectionPath+"bulk-action.approve", batch("2", "3")).AssertNotFound()
	if reads.Load() != 1 || hits.Load() != 0 {
		t.Fatalf("preflight read %d times and executed %d handlers", reads.Load(), hits.Load())
	}
}

func TestBulkTransactionsAndLimits(t *testing.T) {
	cfg := commands(api.Endpoint{Kind: api.BulkUpdate, Fields: []string{"name", "note"}}, api.Endpoint{Kind: api.BulkDelete})
	cfg.Publications[0].PageSize = 2
	res := articles()
	res.AfterWrite = func(_ context.Context, _ resource.Operation, row article) error {
		if row.ID == 4 && row.Name == "Rejected" {
			return errors.New("failed last hook")
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := newApp(t, cfg).WithToken("alice")
	patch := func(value string, ids ...string) map[string]any {
		in := batch(ids...)
		in["values"] = map[string]string{"name": value}
		return in
	}
	update, remove := selectionPath+"bulk-update", selectionPath+"bulk-delete"
	alice.PostJSON(update, patch("One", "1", "2", "4")).AssertBadRequest()
	alice.PostJSON(update, patch("Two", "2", "3")).AssertNotFound()
	alice.PostJSON(update, patch("Rejected", "2", "4")).AssertInternalServerError().AssertDontSee("hook")
	alice.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("data.name", "Sketch").AssertJSONPath("revision", "1")
	hidden := batch("2", "1")
	hidden["values"] = map[string]string{"note": "changed"}
	alice.PostJSON(update, hidden).AssertForbidden()
	alice.PostJSON(remove, batch("2", "1")).AssertForbidden()
	alice.PostJSON(update, patch("Edited", "2", "4")).AssertNoContent()
	for _, id := range []string{"2", "4"} {
		alice.GetJSON(commandPath+id).AssertOK().AssertJSONPath("data.name", "Edited").AssertJSONPath("revision", "2")
	}
	alice.PostJSON(remove, batch("2", "4")).AssertConflict()
	current := batch("2", "4")
	current["records"] = []resource.RevisionedID{{ID: "2", Revision: "2"}, {ID: "4", Revision: "2"}}
	alice.PostJSON(remove, current).AssertNoContent()
	alice.GetJSON(commandPath + "2").AssertNotFound()
	alice.GetJSON(commandPath + "4").AssertNotFound()
}

func TestBulkPreflightChecksListInTransaction(t *testing.T) {
	t.Parallel()
	cfg := commands(api.Endpoint{Kind: api.BulkUpdate, Fields: []string{"name"}})
	cfg.Publications[0].PageSize = 3
	res := articles()
	res.Authorize = func(ctx context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row == nil && db.InTransaction(ctx) {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := newApp(t, cfg).WithToken("alice")
	for _, ref := range []resource.RevisionedID{{ID: "2", Revision: "7"}, {ID: "3", Revision: "1"}} {
		in := batch()
		in["records"] = []resource.RevisionedID{ref}
		in["values"] = map[string]string{"name": "Edited"}
		alice.PostJSON(selectionPath+"bulk-update", in).AssertForbidden()
	}
}

func TestBulkPreflightReadsSelectionOnce(t *testing.T) {
	t.Parallel()
	cfg := commands(api.Endpoint{Kind: api.BulkUpdate, Fields: []string{"note"}})
	cfg.Publications[0].PageSize = 3
	var reads atomic.Int32
	res := articles()
	scope := res.Scope
	res.Scope = func(ctx context.Context, q *model.Builder[article]) *model.Builder[article] {
		reads.Add(1)
		return scope(ctx, q)
	}
	cfg.Resources[0] = flint.Model(res)
	alice := newApp(t, cfg).WithToken("alice")
	// The last ID is outside this account. No writer should run.
	reads.Store(0)
	in := batch("3", "2")
	in["values"] = map[string]string{"note": "forbidden"}
	alice.PostJSON(selectionPath+"bulk-update", in).AssertNotFound()
	if n := reads.Load(); n != 1 {
		t.Fatalf("got %d preflight scope queries, want one", n)
	}
	alice.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("revision", "1")
}

func TestBulkRechecksVisibilityAfterEachWrite(t *testing.T) {
	for _, op := range []api.Operation{api.BulkUpdate, api.BulkDelete} {
		t.Run(string(op), func(t *testing.T) {
			ep := api.Endpoint{Kind: op}
			input := batch("2", "4")
			if op == api.BulkUpdate {
				ep.Fields = []string{"name"}
				input["values"] = map[string]string{"name": "Edited"}
			}
			cfg := commands(ep)
			res := articles()
			var changed atomic.Bool
			res.AfterWrite = func(_ context.Context, _ resource.Operation, row article) error {
				if row.ID == 2 {
					changed.Store(true)
				}
				return nil
			}
			res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
				if op == resource.List && row != nil && row.ID == 4 && changed.Load() {
					return resource.ErrForbidden
				}
				return nil
			}
			cfg.Resources[0] = flint.Model(res)
			alice := newApp(t, cfg).WithToken("alice")
			alice.PostJSON(selectionPath+string(op), input).AssertForbidden()
			if !changed.Load() {
				t.Fatal("the first write did not run")
			}
			changed.Store(false)
			alice.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("data.name", "Sketch").AssertJSONPath("revision", "1")
			alice.GetJSON(commandPath+"4").AssertOK().AssertJSONPath("data.name", "Outline").AssertJSONPath("revision", "1")
		})
	}
}

func TestCustomCommandUsesProjectedLockedValues(t *testing.T) {
	var calls atomic.Int32
	handler := func(ctx context.Context, row api.Record) (map[string]any, error) {
		calls.Add(1)
		if _, ok := row.Values["budget"]; ok || owner(ctx) != "alice" {
			return nil, errors.New("wrong projection")
		}
		if row.ID == "4" {
			row.Values["budget"] = "injected"
			return row.Values, nil
		}
		name, ok := row.Values["name"].(string)
		if !ok {
			return nil, errors.New("missing name")
		}
		return map[string]any{"name": strings.ToUpper(name)}, nil
	}
	cfg := commands(
		api.Endpoint{Kind: api.CustomRead, Key: "summary", Fields: []string{"name", "budget"}, Handle: handler},
		api.Endpoint{Kind: api.CustomUpdate, Key: "normalize", Fields: []string{"name"}, Handle: handler},
	)
	app := newApp(t, cfg)
	read := commandPath + "2/-/custom-read.summary"
	write := commandPath + "2/-/custom-update.normalize"
	app.GetJSON(read).AssertUnauthorized()
	app.WithToken("bob").GetJSON(read).AssertForbidden()
	alice := app.WithToken("alice")
	alice.GetJSON(commandPath + "3/-/custom-read.summary").AssertNotFound()
	alice.PatchJSON(write, map[string]any{"revision": "9"}).AssertConflict()
	alice.PatchJSON(write, map[string]any{"revision": "1", "values": map[string]string{"note": "private"}}).AssertForbidden()
	if calls.Load() != 0 {
		t.Fatal("called host before applying policy")
	}
	alice.GetJSON(read).AssertOK().AssertJSONPath("data.name", "SKETCH").AssertDontSee("budget")
	alice.GetJSON(commandPath + "4/-/custom-read.summary").AssertForbidden().AssertDontSee("injected")
	alice.PatchJSON(commandPath+"4/-/custom-update.normalize", map[string]any{"revision": "1"}).AssertForbidden()
	alice.PatchJSON(write, map[string]any{"revision": "1"}).AssertOK().AssertJSONPath("revision", "2")
	alice.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("data.name", "SKETCH")
}

func TestEndpointsRequireAnExplicitContract(t *testing.T) {
	t.Parallel()
	for _, ep := range []api.Endpoint{
		{Kind: api.List},
		{Kind: api.Action, Key: "missing"},
		{Kind: api.Action, Key: "../approve"},
		{Kind: api.Trash, Fields: []string{"name"}},
		{Kind: api.ForceDelete},
		{Kind: api.BulkUpdate, Fields: []string{"id"}},
		{Kind: api.CustomRead, Key: "total", Fields: []string{"name"}},
		{Kind: api.BulkDelete, Fields: []string{}},
		{Kind: api.History, Fields: []string{"name"}},
		{Kind: api.Restore},
		{Kind: api.RelationList, Key: "bad", Fields: []string{"id"}},
		{Kind: api.Operation("unregistered")},
	} {
		if _, err := api.New(commands(ep)); err == nil {
			t.Errorf("accepted invalid operation %s", ep.Operation())
		}
	}
	ep := api.Endpoint{Kind: api.BulkDelete}
	if _, err := api.New(commands(ep, ep)); err == nil {
		t.Error("accepted duplicate operation")
	}
	cfg := commands(ep)
	cfg.Publications = append(cfg.Publications, api.Publication{
		Name: "shadow", Resource: "articles", Path: "/workspace/-/bulk-delete",
		Create: []string{"name"}, Guest: []api.Operation{api.Create},
	})
	if _, err := api.New(cfg); err == nil {
		t.Error("accepted overlapping guest route")
	}
	cfg = commands(ep)
	cfg.Publications[0].Authenticate = nil
	if _, err := api.New(cfg); err == nil {
		t.Error("missing credentials")
	}
}

func TestCustomEndpointGuestAndLiveFieldCeiling(t *testing.T) {
	ep := api.Endpoint{
		Kind: api.CustomRead, Key: "inspect", Fields: []string{"name", "owner"},
		Handle: func(_ context.Context, row api.Record) (map[string]any, error) { return row.Values, nil },
	}
	cfg := articleAPI()
	cfg.Publications[0].Endpoints = []api.Endpoint{ep}
	cfg.Publications[0].Guest = append(cfg.Publications[0].Guest, ep.Operation())
	var deny atomic.Bool
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		fields := []string{"name"}
		if deny.Load() {
			fields = nil
		}
		return &api.Restrictions{Fields: map[api.Operation][]string{ep.Operation(): fields}}, nil
	}
	app := newApp(t, cfg)
	path := "/api/catalog/1/-/custom-read.inspect"
	app.GetJSON(path).AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONMissingPath("data.owner")
	app.WithHeader("Authorization", "wrong").GetJSON(path).AssertUnauthorized()
	app.GetJSON("/api/catalog/2/-/custom-read.inspect").AssertNotFound()
	deny.Store(true)
	app.GetJSON(path).AssertStatus(http.StatusForbidden)
}
