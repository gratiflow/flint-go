package flint_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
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
	for _, tc := range []struct {
		name, want string
		items      []dashboard.Widget
	}{
		{"nested key", "duplicate widget key", []dashboard.Widget{text, dashboard.Group("group", "Group").Items(text)}},
		{"columns", "columns", []dashboard.Widget{dashboard.Group("group", "Group").Columns(13).Items(text)}},
		{"route", "widget key", []dashboard.Widget{dashboard.Text("../other", "X", "x")}},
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
