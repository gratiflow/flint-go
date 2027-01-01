package flint_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/form"
	"github.com/gratiflow/flint-go/internal/commands"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const widgetComponent = "Flint/Widgets"

func widgetConfig() flint.Config {
	cfg := panelConfig()
	files, _ := cfg.ClientFS.(fstest.MapFS)
	manifest := files["flint-manifest.json"]
	manifest.Data = []byte(strings.Replace(string(manifest.Data), `"Flint/Root"`, `"Flint/Widgets", "Flint/Root"`, 1))
	return cfg
}

func TestWidgetPageWithoutOptionalModules(t *testing.T) {
	for _, base := range []string{"/", "/admin", "/office"} {
		t.Run(base, func(t *testing.T) {
			cfg := widgetConfig()
			cfg.BasePath = base
			calls := 0
			allowed := true
			metric := dashboard.Metric("count", "Count").Value(func(*web.Request) (string, error) { calls++; return "42", nil })
			group := dashboard.Group("details", "Details").Authorize(func(*web.Request) error {
				if !allowed {
					return resource.ErrForbidden
				}
				return nil
			}).Items(metric, dashboard.Metric("private", "Private").Authorize(denyReport).Value(func(*web.Request) (string, error) {
				t.Error("denied loader ran")
				return "", nil
			}))
			columns := []flint.GridColumn{{Key: "city", Label: "City"}}
			grid := flint.GridWidget("late", flint.Grid{Title: "Late", Searchable: true, Columns: columns},
				func(_ context.Context, q datagrid.Query) (datagrid.Page[flint.GridRow], error) {
					calls++
					if q.Search != "York" || q.PageURL.Path != "/desk/_widgets/late" {
						t.Errorf("query: %+v", q)
					}
					rows := []flint.GridRow{{ID: "3", Values: map[string]any{"city": "York", "internal": "private"}}}
					return datagrid.Page[flint.GridRow]{Rows: rows}, nil
				})
			opts := flint.PageOptions{ID: "desk", Title: "Desk", Path: "/desk", Widgets: []dashboard.Widget{group, grid}}
			p := flint.New(cfg, flint.PageWith(opts, func(*web.Request) (string, error) { return "host", nil }))
			c := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{p}})
			url := p.URL("/desk")
			path := url + "/_widgets/"
			c.Get(url).AssertOK().AssertInertia(widgetComponent).AssertProp("data", "host").
				AssertProp("widgetPage.id", "desk").AssertPropMissing("widgetPage.widgets.0.url").
				AssertProp("widgetPage.widgets.0.items.0.url", path+"count").AssertPropMissing("widgetPage.widgets.0.items.1").
				AssertProp("widgetPage.widgets.1.url", path+"late")
			c.GetJSON(path + "unknown").AssertStatus(http.StatusNotFound)
			c.GetJSON(path + "private").AssertStatus(http.StatusForbidden)
			c.GetJSON(path + "late?sort=internal").AssertStatus(http.StatusBadRequest)
			if calls != 0 {
				t.Fatal("eager or unauthorized source")
			}
			c.GetJSON(path+"count").AssertOK().AssertJSONPath("value", "42")
			c.GetJSON(path+"late?filter.search=York").AssertOK().AssertJSONPath("grid.rows.0.values.city", "York").
				AssertJSONMissingPath("grid.rows.0.values.internal")
			allowed = false
			c.GetJSON(path + "count").AssertStatus(http.StatusForbidden)
			c.Get(url).AssertOK().AssertProp("widgetPage.widgets.0.key", "late").AssertPropMissing("widgetPage.widgets.1")
			if calls != 2 {
				t.Fatalf("expected exactly two reads, got %d", calls)
			}
		})
	}
}

func TestWidgetPageValidation(t *testing.T) {
	text := dashboard.Text("message", "Note", "Hello")
	page := func(w ...dashboard.Widget) flint.Module {
		return flint.Page(flint.PageOptions{ID: "desk", Path: "/desk", Title: "Desk", Widgets: w})
	}
	assertStartupError(t, flint.New(panelConfig(), page(text)), widgetComponent)
	assertStartupError(t, flint.New(widgetConfig(), flint.Page(flint.PageOptions{
		ID: "desk", Title: "Desk", Path: "/desk/{team}", Widgets: []dashboard.Widget{text},
	})), `widget page "desk" needs a static path`)
	assertStartupError(t, flint.New(widgetConfig(), flint.Page(flint.PageOptions{
		ID: "desk", Title: "Desk", Path: "/desk", HeaderActions: []dashboard.Widget{text},
	})), `header widget "message" must be a resource command`)
	assertStartupError(t, flint.New(widgetConfig(), flint.Page(flint.PageOptions{
		ID: "desk", Title: "Desk", Path: "/desk", Widgets: []dashboard.Widget{dashboard.Group("group", "Group").Items(text)},
		HeaderActions: []dashboard.Widget{dashboard.ResourceCommand("message", "orders", "print")},
	})), `duplicate widget key "message"`)
	for _, tc := range []struct {
		name, want string
		items      []dashboard.Widget
	}{
		{"nested key", "duplicate widget key", []dashboard.Widget{text, dashboard.Group("group", "Group").Items(text)}},
		{"columns", "columns", []dashboard.Widget{dashboard.Group("group", "Group").Columns(13).Items(text)}},
		{"route", "widget key", []dashboard.Widget{dashboard.Text("../other", "X", "x")}},
		{"missing metric source", "missing data source", []dashboard.Widget{dashboard.Metric("total", "Total").Count()}},
		{"unregistered count target", `widget "total" resource "orders"`, []dashboard.Widget{
			dashboard.Metric("total", "Total").CountFrom(flint.ResourceLink("orders")),
		}},
		{"unbound grid", "missing grid source", []dashboard.Widget{{Key: "grid", Kind: "grid", Title: "Orders", Span: 12}}},
		{"unbound command", "inconsistent resource command", []dashboard.Widget{
			{Key: "print", Kind: "command", Title: "Print", Span: 12},
		}},
		{"missing resource", "unknown resource", []dashboard.Widget{dashboard.ResourceList("queue", "Queue").From("missing")}},
		{"empty allowlist", "invalid declaration", []dashboard.Widget{
			dashboard.ResourceList("queue", "Queue").BulkActions().From("orders"),
		}},
		{"grid", "invalid declaration", []dashboard.Widget{flint.GridWidget("grid", flint.Grid{}, nil)}},
		{"permission", "requires Access", []dashboard.Widget{dashboard.Group("group", "Group").Permission("staff.read").Items(text)}},
	} {
		t.Run(tc.name, func(t *testing.T) { assertStartupError(t, flint.New(widgetConfig(), page(tc.items...)), tc.want) })
	}
}

func TestWidgetResourceConfiguration(t *testing.T) {
	type order struct {
		ID       int64
		Revision int64
		Status   string
	}
	type input struct{ Status string }
	orders := flint.Model(flint.Resource[order]{
		Key: "orders", Title: "Orders", Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		Fields: []flint.Field{fields.Text("status", "Status")}, Scope: flint.AllRows[order],
		Authorize: func(context.Context, resource.Operation, *order) error { return nil },
	})
	update := flint.FormAction[order, input]("set-status", "Set status").
		Authorize(func(context.Context, order) error { return nil }).
		Fields(fields.Text("status", "Status")).Writes("status").
		Handle(func(_ context.Context, _ order, in input) (map[string]any, error) {
			return map[string]any{"status": in.Status}, nil
		})
	resolve := flint.ActionFormResolver[order, input]{
		Resolve: func(_ context.Context, in flint.ActionFormInput[order, input]) (flint.ActionFormState, error) {
			return flint.ActionFormState{Values: map[string]any{"status": in.Record.Status}}, nil
		},
	}
	t.Run("doctor checks widget-only form requirements", func(t *testing.T) {
		original := os.Args
		os.Args = []string{original[0], "flint:doctor"}
		t.Cleanup(func() { os.Args = original })
		action := update.Fields(fields.Text("status", "Status", fields.Component("desk.editor"))).ResolveForm(resolve)
		placed := dashboard.ResourceList("queue", "Queue").RowActions(flint.RowAction[order](action)).From("orders")
		desk := flint.Page(flint.PageOptions{ID: "desk", Path: "/desk", Title: "Desk", Widgets: []dashboard.Widget{placed}})
		checkWidgetDoctor(t, flint.CRUD(orders), desk)
	})
	list := dashboard.ResourceList("queue", "Queue")
	// With the "widget:desk:" prefix, this placement fills the 255-byte workspace key.
	maxKey := strings.Repeat("a", 243)
	placed := dashboard.ResourceList(maxKey, "Queue").RowActions(flint.RowAction[order](update)).From("orders")
	valid := flint.Page(flint.PageOptions{ID: "desk", Path: "/desk", Title: "Desk", Widgets: []dashboard.Widget{placed}})
	c := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{flint.New(widgetConfig(), flint.CRUD(orders), valid)}})
	c.Get("/admin/desk").AssertOK().AssertProp("widgetPage.widgets.0.url", "/admin/desk/_widgets/"+maxKey)

	for _, tc := range []struct {
		name string
		list dashboard.ResourceListSpec
		want string
	}{
		{"unknown row action", list.RowActions(flint.RowActionRef("cancel")), `unknown row action "cancel"`},
		{"unknown bulk action", list.BulkActions(flint.BulkActionRef("ship", flint.SelectedRows)), `unknown bulk action "ship"`},
		{"list header", list.HeaderActions(dashboard.Text("note", "Note", "Hello")), `header widget "note" must be a resource command`},
		{
			"local permission", list.RowActions(flint.RowAction[order](update.Permission("orders.update"))),
			`permission "orders.update" requires Access`,
		},
		{"local resolver", list.RowActions(flint.RowAction[order](update.ResolveForm(resolve))), "actionFormState"},
		{"workspace overflow", dashboard.ResourceList(maxKey+"a", "Queue"), "workspace key exceeds 255 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := flint.Page(flint.PageOptions{
				ID: "desk", Path: "/desk", Title: "Desk", Widgets: []dashboard.Widget{tc.list.From("orders")},
			})
			assertStartupError(t, flint.New(widgetConfig(), flint.CRUD(orders), page), tc.want)
		})
	}
}

func checkWidgetDoctor(t *testing.T, crud, desk flint.Module) {
	t.Helper()
	for _, tc := range []struct {
		name      string
		feature   bool
		component bool
	}{{"installed", true, true}, {"missing actionFormState", false, true}, {"missing component", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := widgetConfig()
			files, _ := cfg.ClientFS.(fstest.MapFS)
			manifest := files["flint-manifest.json"]
			if tc.feature {
				manifest.Data = []byte(strings.Replace(string(manifest.Data), `"contract": 9`, `"contract": 9, "actionFormState": true`, 1))
			}
			if tc.component {
				manifest.Data = []byte(strings.Replace(string(manifest.Data), `"components": []`, `"components": ["desk.editor"]`, 1))
			}
			panel := flint.New(cfg, crud, desk)
			app := laraveltest.New(t, laravel.Options{
				Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{panel},
				Routes: fetchNoteRoutes(panel, testRoute, testRoute),
			}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
			ok := tc.feature && tc.component
			cmd := app.Command("flint:doctor --json --require-fetch=site:PATCH:site.update")
			expected := map[string]string{"client.manifest": "ok", "registry.routes": "ok", "client.expectations": "ok"}
			if ok {
				cmd.AssertSuccessful()
			} else {
				cmd.AssertExitCode(1)
				expected["client.manifest"] = "fail"
				expected["registry.routes"] = "warn"
				expected["client.expectations"] = "fail"
			}
			var report commands.DoctorReport
			if json.Unmarshal([]byte(cmd.Stdout), &report) != nil || report.OK != ok ||
				strings.Join(report.Info.RequiredCapabilities, ",") != "actionFormState" ||
				report.Info.AssetStatus != "legacy" {
				t.Fatalf("unexpected widget diagnostics: %s", cmd.Stdout)
			}
			for _, check := range report.Checks {
				if expected[check.ID] == check.Status {
					delete(expected, check.ID)
				}
			}
			if len(expected) > 0 {
				t.Fatalf("missing checks %v in %s", expected, cmd.Stdout)
			}
		})
	}
}

func TestGridWidgetSourceErrors(t *testing.T) {
	grid := flint.Grid{
		Title: "Orders", Columns: []flint.GridColumn{{Key: "status", Label: "Status"}},
		Filters: []form.Field{form.Select("status", "Status", form.Choice{Value: "new", Label: "New"})},
		Links:   []flint.GridAction{{Key: "help", Label: "Help", Path: "/help"}},
	}
	calls := 0
	var sourceErr error
	queue := flint.GridWidget("queue", grid, func(_ context.Context, query datagrid.Query) (datagrid.Page[flint.GridRow], error) {
		calls++
		if query.Filters["status"] != "new" {
			t.Errorf("unexpected filters: %v", query.Filters)
		}
		rows := []flint.GridRow{{ID: "1", Values: map[string]any{"status": "private-order"}}}
		return datagrid.Page[flint.GridRow]{Rows: rows}, sourceErr
	})
	// Reusing the host's grid for a different page must not change accepted inputs or links.
	grid.Filters[0].Choices[0].Value = "archived"
	grid.Links[0].Path = "/other"
	page := flint.Page(flint.PageOptions{ID: "desk", Path: "/desk", Title: "Desk", Widgets: []dashboard.Widget{queue}})
	c := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{flint.New(widgetConfig(), page)}})
	const path = "/admin/desk/_widgets/queue?filter.status="
	c.GetJSON(path + "archived").AssertStatus(http.StatusBadRequest)
	if calls != 0 {
		t.Fatal("invalid filter reached the grid source")
	}
	for _, tc := range []struct {
		err    error
		status int
	}{
		{resource.ErrForbidden, http.StatusForbidden},
		{resource.ErrNotFound, http.StatusNotFound},
		{resource.ErrInvalidQuery, http.StatusBadRequest},
		{errors.New("query failed"), http.StatusInternalServerError},
	} {
		sourceErr = fmt.Errorf("private-diagnostic: %w", tc.err)
		c.GetJSON(path + "new").AssertStatus(tc.status).AssertDontSee("private-order").AssertDontSee("private-diagnostic")
	}
	sourceErr = nil
	c.GetJSON(path+"new").AssertOK().AssertJSONPath("grid.rows.0.values.status", "private-order").
		AssertJSONPath("grid.links.0.url", "/admin/help")
}
