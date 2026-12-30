package e2etest_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const (
	reviewList     = "/office/review"
	collectionPath = "/office/orders/collection-actions/"
	attemptID      = "0123456789abcdef0123456789abcdef"
)

func collectionOrders(actions ...flint.CollectionAction) flint.Resource[listEntry] {
	res := flint.Resource[listEntry]{
		Key: "orders", Title: "Orders", DisableUpdate: true,
		Fields: []flint.Field{
			fields.Text("name", "Name", fields.Searchable()),
			fields.Integer("city", "City"),
		},
		Scope: func(_ context.Context, q *model.Builder[listEntry]) *model.Builder[listEntry] {
			return q.WhereEq("team", "staff")
		},
		Authorize: func(_ context.Context, op resource.Operation, _ *listEntry) error {
			if op != resource.List {
				return resource.ErrForbidden
			}
			return nil
		},
		Filters:           []crud.Option[listEntry]{crud.WithFilters(crud.Exact[listEntry]("city"))},
		CollectionActions: actions,
	}
	res.Routes.List.Path = "/review"
	return res
}

func collectionClient(t *testing.T, res flint.Resource[listEntry]) *laraveltest.Client {
	t.Helper()
	return collectionClientAt(t, "/office", res)
}

func collectionClientAt(t *testing.T, base string, res flint.Resource[listEntry], extra ...flint.Module) *laraveltest.Client {
	t.Helper()
	cfg := panelConfig()
	cfg.BasePath, cfg.ClientFS = base, nil
	cfg.SelectionStorage = flint.SelectionStorage{Mode: flint.MemoryThenTempFile, MemoryBytes: 20, TempDir: t.TempDir()}
	panel := flint.New(cfg, append([]flint.Module{flint.CRUD(flint.Model(res))}, extra...)...)
	app := laraveltest.New(t, appearanceAppOptions(t, panel, "ca_"))
	db.From(app.Context()).Pool().SetMaxOpenConns(1)
	execConnectionFixture(t, app.Context(),
		"CREATE TABLE list_entries (id INTEGER PRIMARY KEY, team TEXT, city INTEGER, name TEXT, active BOOLEAN)",
		`WITH RECURSIVE seq(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM seq WHERE id < 1001)
		INSERT INTO list_entries SELECT id,CASE WHEN id=1001 THEN 'other' ELSE 'staff' END,
		CASE WHEN id<=600 THEN 1 ELSE 2 END,
		CASE WHEN id BETWEEN 601 AND 650 OR id=1001 THEN 'match' ELSE 'other' END,true FROM seq`)
	return app
}

func collectionIDs(first, last int) []string {
	var ids []string
	for i := first; i <= last; i++ {
		ids = append(ids, strconv.Itoa(i))
	}
	return ids
}

func selectedRows(token string, ids []string) map[string]any {
	records := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		records = append(records, map[string]string{"id": id})
	}
	return map[string]any{"context": token, "mode": "selected", "records": records}
}

func readSelection(ctx context.Context, in flint.CollectionInput) ([]string, error) {
	var ids []string
	err := in.Selection.ForEachBatch(ctx, 17, func(rows []resource.RevisionedID) error {
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return nil
	})
	if err == nil && len(ids) != in.Selection.Count() {
		return nil, fmt.Errorf("read %d of %d", len(ids), in.Selection.Count())
	}
	return ids, err
}

func TestCollectionActionHTTPFilters(t *testing.T) {
	t.Parallel()
	var got []string
	calls := 0
	res := collectionOrders(flint.CollectionAction{
		Key: "report", Label: "Report",
		Selection: []flint.SelectionMode{flint.SelectedRows, flint.FilteredRows, flint.AllAccessibleRows},
		Apply: func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
			calls++
			var err error
			got, err = readSelection(ctx, in)
			return flint.ActionEffect{Notice: "Ready", OperationID: "report-42", RedirectURL: "/office/review?filter.city=2"}, err
		},
	})
	res.DefaultFilters = map[string]string{"city": "1"}
	app := collectionClient(t, res)
	const path = collectionPath + "report"
	defaults := app.Get(reviewList).AssertOK().AssertProp("total", 600).Prop[string]("collectionActions.0.context")
	token := app.Get(reviewList+"?filter.city=2&filter.search=match&page=2").AssertOK().AssertProp("total", 50).
		AssertProp("collectionActions.0.url", path).Prop[string]("collectionActions.0.context")
	for i, tc := range []struct {
		selection map[string]any
		want      []string
	}{
		{selectedRows(token, collectionIDs(601, 610)), collectionIDs(601, 610)},
		{map[string]any{"mode": "filtered", "context": token}, collectionIDs(601, 650)},
		{map[string]any{"mode": "allAccessible", "context": token}, collectionIDs(1, 1000)},
		{map[string]any{"mode": "filtered", "context": defaults}, collectionIDs(1, 600)},
	} {
		app.PostJSON(path, map[string]any{"phase": "apply", "requestId": fmt.Sprintf("%032x", i+1), "selection": tc.selection}).
			AssertOK().AssertJSONPath("effect.notice", "Ready").AssertJSONPath("effect.operationId", "report-42").
			AssertJSONPath("effect.redirectUrl", "/office/review?filter.city=2")
		if calls != i+1 || !slices.Equal(got, tc.want) {
			t.Fatalf("case %d: calls %d, IDs %v, want %v", i, calls, got, tc.want)
		}
	}
	for _, bad := range []map[string]any{
		{"confirmed": true},
		{"phase": "apply", "requestId": attemptID, "selection": map[string]string{"mode": "filtered"}},
		{"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, nil)},
		{"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, []string{"601", "601"})},
		{"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, []string{"601", "651"})},
		{"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, []string{"601", "1001"})},
		{"phase": "apply", "selection": selectedRows(token, []string{"601"})},
	} {
		if response := app.PostJSON(path, bad); response.Status < 400 || response.Status >= 500 || calls != 4 {
			t.Fatalf("invalid request reached handler: %d calls, response %d %s", calls, response.Status, response.Body)
		}
	}
}

type collectionPreview struct {
	Confirmation string `json:"confirmation"`
	RequestID    string `json:"requestId"`
}

func (p collectionPreview) apply() map[string]any {
	return map[string]any{"phase": "apply", "requestId": p.RequestID, "confirmation": p.Confirmation}
}

func TestCollectionActionHTTPConfirmation(t *testing.T) {
	t.Parallel()
	var plans, applies int
	tenant, version := "east", "price-1"
	allowed := true
	var admissionErr, rowErr error
	res := collectionOrders(flint.CollectionAction{
		Key: "archive", Label: "Archive",
		Selection: []flint.SelectionMode{flint.FilteredRows, flint.AllAccessibleRows},
		Fields:    []flint.Field{fields.Text("reason", "Reason", fields.Required())},
		Authorize: func(context.Context) error {
			if admissionErr != nil {
				return admissionErr
			}
			if !allowed {
				return resource.ErrForbidden
			}
			return nil
		},
		Plan: func(ctx context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
			plans++
			ids, err := readSelection(ctx, in)
			return flint.ActionPlan{CanApply: true, Summary: strings.Join(ids, ","), Version: version}, err
		},
		Apply: func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
			applies++
			if in.PlanVersion != version {
				return flint.ActionEffect{}, flint.ErrPlanChanged
			}
			ids, err := readSelection(ctx, in)
			return flint.ActionEffect{Notice: strings.Join(ids, ",")}, err
		},
	})
	res.SelectionScope = func(context.Context) (string, error) { return tenant, nil }
	check := res.Authorize
	res.Authorize = func(ctx context.Context, op resource.Operation, row *listEntry) error {
		if row != nil && rowErr != nil {
			return rowErr
		}
		return check(ctx, op, row)
	}
	app := collectionClient(t, res)
	const path = collectionPath + "archive"
	token := app.Get(reviewList + "?filter.search=match").AssertOK().Prop[string]("collectionActions.0.context")
	selection := map[string]string{"mode": "filtered", "context": token}
	values := map[string]string{"reason": "obsolete"}
	plan := app.PostJSON(path, map[string]any{"phase": "plan", "selection": selection, "values": values}).
		AssertOK().AssertJSONPath("canApply", true).
		AssertJSONPath("summary", strings.Join(collectionIDs(601, 650), ",")).JSON[collectionPreview]()
	payload := plan.apply()
	payload["selection"], payload["values"] = selection, values
	admissionErr = errors.Join(access.ErrUnavailable, resource.ErrForbidden)
	app.Get(reviewList).AssertStatus(http.StatusServiceUnavailable)
	admissionErr = errors.Join(access.ErrUnavailable, &resource.ConflictError{})
	app.PostJSON(path, payload).AssertStatus(http.StatusServiceUnavailable)
	admissionErr = nil
	rowErr = errors.Join(access.ErrUnavailable, &resource.ValidationError{})
	app.PostJSON(path, payload).AssertStatus(http.StatusServiceUnavailable)
	rowErr = nil
	allowed = false
	app.PostJSON(path, payload).AssertForbidden()
	allowed = true
	tenant = "west"
	changing := func() {
		t.Helper()
		app.PostJSON(path, payload).AssertConflict().AssertJSONPath("code", "plan_changed")
		if plans != 1 || applies != 0 {
			t.Fatalf("changed confirmation reached app: plans %d applies %d", plans, applies)
		}
	}
	changing()
	tenant = "east"
	values["reason"] = "other"
	changing()
	values["reason"] = "obsolete"
	selection["mode"] = "allAccessible"
	changing()
	selection["mode"] = "filtered"
	payload["requestId"] = attemptID
	changing()
	payload["requestId"] = plan.RequestID
	execConnectionFixture(t, app.Context(),
		"UPDATE list_entries SET name='other' WHERE id=610", "UPDATE list_entries SET name='match' WHERE id=651")
	changing()
	execConnectionFixture(t, app.Context(),
		"UPDATE list_entries SET name='match' WHERE id=610", "UPDATE list_entries SET name='other' WHERE id=651")
	version = "price-2"
	app.PostJSON(path, payload).AssertConflict()
	if plans != 1 || applies != 1 {
		t.Fatalf("version mismatch: plans %d, applies %d", plans, applies)
	}
	version = "price-1"
	app.PostJSON(path, payload).AssertOK().AssertJSONPath("effect.notice", strings.Join(collectionIDs(601, 650), ","))
	if plans != 1 || applies != 2 {
		t.Fatalf("unexpected callbacks: plans %d applies %d", plans, applies)
	}
}

func TestCollectionActionHTTPCustomLists(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"resource", "typed", "route"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			checkCollectionQueue(t, kind)
		})
	}
}

func checkCollectionQueue(t *testing.T, kind string) {
	t.Helper()
	var lists, calls int
	res := collectionOrders(flint.CollectionAction{
		Key: "report", Label: "Report",
		Selection: []flint.SelectionMode{flint.SelectedRows, flint.FilteredRows, flint.AllAccessibleRows},
		Apply: func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
			calls++
			ids, err := readSelection(ctx, in)
			return flint.ActionEffect{Notice: strings.Join(ids, ",")}, err
		},
	})
	res.Scope = func(_ context.Context, q *model.Builder[listEntry]) *model.Builder[listEntry] {
		return q.WhereEq("team", "staff").WhereEq("city", 2)
	}
	queue := collectionIDs(611, 622)
	want := queue
	res.SelectionSource = func(_ context.Context, q flint.SelectionQuery, emit func([]string) error) error {
		for batch := range slices.Chunk(queue, 5) {
			var members []string
			for _, id := range batch {
				if q.Mode != flint.SelectedRows || slices.Contains(q.IDs, id) {
					members = append(members, id)
				}
			}
			if err := emit(members); err != nil {
				return err
			}
		}
		return nil
	}
	switch kind {
	case "typed":
		res.Handlers.List = func(_ context.Context, q resource.Query) (datagrid.Page[listEntry], error) {
			lists++
			out := datagrid.Page[listEntry]{Page: q.Page, PageSize: 5, Total: len(queue)}
			start := min(len(queue), (q.Page-1)*5)
			for _, id := range queue[start:min(start+5, len(queue))] {
				key, err := strconv.ParseInt(id, 10, 64)
				if err != nil {
					return out, err
				}
				out.Rows = append(out.Rows, listEntry{ID: key})
			}
			return out, nil
		}
	case "route":
		res.Routes.List.Handler = func(r *web.Request) *web.Response {
			lists++
			desc, err := flint.DescribeCollectionAction(r, "orders", "report", resource.Query{})
			if err != nil {
				return web.Fail(err)
			}
			return web.JSON(map[string]any{"ids": queue[:5], "command": desc})
		}
	default:
		res.SelectionSource = nil
		want = collectionIDs(601, 1000)
	}
	app := collectionClient(t, res)
	const path = collectionPath + "report"
	token := checkQueuePages(t, app, kind, path)
	before := lists
	for i, mode := range []string{"filtered", "allAccessible"} {
		app.PostJSON(path, map[string]any{
			"phase": "apply", "requestId": fmt.Sprintf("%032x", i+1),
			"selection": map[string]string{"mode": mode, "context": token},
		}).
			AssertOK().AssertJSONPath("effect.notice", strings.Join(want, ","))
	}
	outside := app.PostJSON(path, map[string]any{
		"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, []string{"611", "623"}),
	})
	if kind == "resource" {
		outside.AssertOK().AssertJSONPath("effect.notice", "611,623")
	} else {
		outside.AssertConflict()
		if calls != 2 || lists != before {
			t.Fatalf("custom list was replayed or ID outside queue accepted: %d reads, %d calls", lists, calls)
		}
	}
}

func TestCollectionActionHTTPPlanOnlyAndLegacy(t *testing.T) {
	t.Parallel()
	var runs, plans, writes int
	res := collectionOrders(flint.CollectionAction{
		Key: "sync", Label: "Sync", Confirm: true,
		Run: func(context.Context, map[string]any) (flint.ActionEffect, error) {
			runs++
			return flint.ActionEffect{Notice: "Synced"}, nil
		},
	}, flint.CollectionAction{
		Key: "reindex", Label: "Reindex",
		Fields: []flint.Field{fields.Boolean("full", "Full")},
		Plan: func(_ context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
			plans++
			if in.Selection != nil {
				return flint.ActionPlan{}, resource.ErrInvalidQuery
			}
			full, ok := in.Values["full"].(bool)
			return flint.ActionPlan{CanApply: ok && !full, Summary: "One shard", Version: "v1"}, nil
		},
		Apply: func(_ context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
			writes++
			full, ok := in.Values["full"].(bool)
			if in.Selection != nil || in.PlanVersion != "v1" || !ok || full {
				return flint.ActionEffect{}, resource.ErrInvalidQuery
			}
			return flint.ActionEffect{Notice: "Rebuilt"}, nil
		},
	})
	app := collectionClient(t, res)
	const legacy = collectionPath + "sync"
	const path = collectionPath + "reindex"
	app.PostJSON(legacy, map[string]bool{"confirmed": false}).AssertUnprocessable()
	app.PostJSON(legacy, map[string]bool{"confirmed": true}).AssertOK().AssertJSONPath("effect.notice", "Synced")
	app.PostJSON(path, map[string]bool{"confirmed": true}).AssertBadRequest()
	disallowed := app.PostJSON(path, map[string]any{"phase": "plan", "values": map[string]bool{"full": true}}).
		AssertOK().AssertJSONPath("canApply", false).AssertJSONPath("summary", "One shard").JSON[collectionPreview]()
	if disallowed.Confirmation != "" || disallowed.RequestID != "" {
		t.Fatal("blocked plan returned apply credentials")
	}
	values := map[string]bool{"full": false}
	plan := app.PostJSON(path, map[string]any{"phase": "plan", "values": values}).
		AssertOK().AssertJSONPath("canApply", true).JSON[collectionPreview]()
	payload := plan.apply()
	payload["values"] = values
	app.PostJSON(path, payload).AssertOK().AssertJSONPath("effect.notice", "Rebuilt")
	if runs != 1 || plans != 2 || writes != 1 {
		t.Fatalf("runs %d, plans %d, writes %d", runs, plans, writes)
	}
}

func TestCollectionActionHTTPReplayAccess(t *testing.T) {
	t.Parallel()
	var lookups, writes, plans int
	var receipt flint.CollectionAttempt
	var denyList, denyAction bool
	res := collectionOrders(flint.CollectionAction{
		Key: "archive", Label: "Archive", Idempotent: true, Selection: []flint.SelectionMode{flint.FilteredRows},
		Authorize: func(context.Context) error {
			if denyAction {
				return resource.ErrForbidden
			}
			return nil
		},
		Plan: func(_ context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
			plans++
			return flint.ActionPlan{CanApply: true, Summary: strconv.Itoa(in.Selection.Count()), Version: "v1"}, nil
		},
		LookupResult: func(_ context.Context, attempt flint.CollectionAttempt) (*flint.ActionEffect, error) {
			lookups++
			if receipt.RequestID == "" {
				return nil, nil //nolint:nilnil // Verified absence of a previous receipt.
			}
			if receipt != attempt || attempt.Fingerprint == "" {
				return nil, flint.ErrPlanChanged
			}
			return &flint.ActionEffect{Notice: "Archived 50"}, nil
		},
		Apply: func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
			writes++
			n, err := db.Table("list_entries").WhereEq("team", "staff").WhereEq("name", "match").Update(ctx, db.Values{"name": "archived"})
			if err != nil {
				return flint.ActionEffect{}, err
			}
			receipt = in.CollectionAttempt
			return flint.ActionEffect{Notice: fmt.Sprintf("Archived %d", n)}, nil
		},
	})
	res.Routes.List.Authorize = func(*web.Request) error {
		if denyList {
			return resource.ErrForbidden
		}
		return nil
	}
	res.Routes.List.Middleware = []web.Middleware{web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		if r.Header.Get("X-Queue") != "staff" {
			return web.Abort(http.StatusForbidden)
		}
		return next(r)
	})}
	app := collectionClient(t, res)
	staff := app.WithHeader("X-Queue", "staff")
	const path = collectionPath + "archive"
	const list = reviewList + "?filter.search=match"
	token := staff.Get(list).AssertOK().Prop[string]("collectionActions.0.context")
	selection := map[string]string{"mode": "filtered", "context": token}
	request := map[string]any{"phase": "plan", "selection": selection}
	app.PostJSON(path, request).AssertForbidden()
	plan := staff.PostJSON(path, request).AssertOK().AssertJSONPath("summary", "50").JSON[collectionPreview]()
	payload := plan.apply()
	payload["selection"] = selection
	app.PostJSON(path, payload).AssertForbidden()
	staff.PostJSON(path, payload).AssertOK().AssertJSONPath("effect.notice", "Archived 50")
	staff.Get(list).AssertOK().AssertProp("total", 0)
	denyList = true
	staff.PostJSON(path, payload).AssertForbidden()
	denyList, denyAction = false, true
	staff.PostJSON(path, payload).AssertForbidden()
	denyAction = false
	staff.PostJSON(path, payload).AssertOK().AssertJSONPath("effect.notice", "Archived 50")
	if writes != 1 || lookups != 2 || plans != 1 {
		t.Fatalf("plans %d, lookups %d, writes %d", plans, lookups, writes)
	}
}

func TestCollectionActionHTTPAlternateListEntry(t *testing.T) {
	t.Parallel()
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%t", direct), func(t *testing.T) {
			t.Parallel()
			res := collectionOrders(flint.CollectionAction{
				Key: "report", Label: "Report", Selection: []flint.SelectionMode{flint.FilteredRows},
				Apply: func(context.Context, flint.CollectionInput) (flint.ActionEffect, error) {
					return flint.ActionEffect{}, resource.ErrForbidden
				},
			})
			res.DirectView = direct
			res.SelectionSource = flint.ResourceSelection()
			res.Routes.List.Handler = func(*web.Request) *web.Response { return web.JSON("custom") }
			nav := flint.RecordNavigation(flint.RecordNavigationOptions{Resources: []string{"orders"}})
			app := collectionClientAt(t, "/office", res, flint.Search(), nav)
			app.Get("/office/navigation/records/orders/1").AssertOK().AssertProp("openRecord.id", "1").
				AssertPropMissing("collectionActions")
			if direct {
				app.Get("/office/orders/1/view").AssertOK().AssertProp("openRecord.id", "1").
					AssertPropMissing("collectionActions")
			}
		})
	}
}

func TestCollectionActionHTTPOverlappingRoute(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"/", "/admin", "/office"} {
		t.Run("base"+base, func(t *testing.T) {
			t.Parallel()
			var updates, runs, applies int
			res := collectionOrders(flint.CollectionAction{
				Key: "save", Label: "Save report", Selection: []flint.SelectionMode{flint.SelectedRows},
				Apply: func(context.Context, flint.CollectionInput) (flint.ActionEffect, error) {
					applies++
					return flint.ActionEffect{Notice: "Saved report"}, nil
				},
			}, flint.CollectionAction{
				Key: "sync", Label: "Sync",
				Run: func(context.Context, map[string]any) (flint.ActionEffect, error) {
					runs++
					return flint.ActionEffect{Notice: "Synced"}, nil
				},
			})
			res.Key, res.DisableUpdate = "tasks", false
			res.Authorize = func(context.Context, resource.Operation, *listEntry) error { return nil }
			update := func(r *web.Request) *web.Response {
				updates++
				return web.JSON(map[string]string{"updated": r.PathValue("id")})
			}
			res.Routes.Update = flint.Route{Method: http.MethodPost, Path: "/tasks/{id}/save", Handler: update}
			app := collectionClientAt(t, base, res)
			prefix := strings.TrimSuffix(base, "/")
			path := prefix + "/tasks/collection-actions/"
			page := app.Get(prefix+"/review").AssertOK().AssertProp("collectionActions.0.url", path+"save")
			token := page.Prop[string]("collectionActions.0.context")
			app.PostJSON(path+"save", map[string]any{
				"phase": "apply", "requestId": attemptID, "selection": selectedRows(token, []string{"1"}),
			}).AssertOK().AssertJSONPath("effect.notice", "Saved report")
			app.PostJSON(path+"sync", map[string]any{}).AssertOK().AssertJSONPath("effect.notice", "Synced")
			app.PostJSON(prefix+"/tasks/1/save", map[string]any{}).AssertOK().AssertJSONPath("updated", "1")
			if updates != 1 || runs != 1 || applies != 1 {
				t.Fatalf("updates=%d runs=%d applies=%d", updates, runs, applies)
			}
		})
	}
}

func checkQueuePages(t *testing.T, app *laraveltest.Client, kind, path string) string {
	t.Helper()
	var token string
	switch kind {
	case "route":
		page := app.GetJSON(reviewList).AssertOK().AssertJSONPath("ids.0", "611").AssertJSONPath("command.url", path)
		token = page.JSON[struct {
			Command flint.CollectionActionDescriptor `json:"command"`
		}]().Command.Context
	case "typed":
		for i, first := range []string{"611", "616", "621"} {
			page := app.Get(fmt.Sprintf("%s?page=%d", reviewList, i+1)).AssertOK().AssertProp("total", 12).AssertProp("rows.0.id", first)
			if size := len(page.Prop[[]any]("rows")); size != min(5, 12-5*i) {
				t.Fatalf("page %d: %d rows", i+1, size)
			}
			token = page.Prop[string]("collectionActions.0.context")
		}
	default:
		token = app.Get(reviewList).AssertOK().AssertProp("total", 400).Prop[string]("collectionActions.0.context")
	}
	return token
}
