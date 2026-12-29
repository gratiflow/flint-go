package e2etest_test

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestDashboardCountFrom(t *testing.T) {
	t.Parallel()
	allowed := true
	fieldPolicy := resource.AllFields()
	entries := flint.Model(flint.Resource[listEntry]{
		Key: "entries", Title: "Entries", DirectView: true,
		Fields:     []flint.Field{fields.Text("name", "Name", fields.Searchable()), fields.Integer("city", "City")},
		Pagination: datagrid.Pagination{DefaultSize: 10, Sizes: []int{5, 10}},
		Scope: func(_ context.Context, q *model.Builder[listEntry]) *model.Builder[listEntry] {
			return q.WhereEq("team", "staff")
		},
		Authorize: func(_ context.Context, op resource.Operation, _ *listEntry) error {
			if op == resource.List && !allowed {
				return resource.ErrForbidden
			}
			return nil
		},
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) { return fieldPolicy, nil },
		ListScope: func(context.Context, map[string]string) (crud.Predicate[listEntry], error) {
			return func(q *model.Builder[listEntry]) *model.Builder[listEntry] { return q.WhereEq("active", true) }, nil
		},
		Filters:        []crud.Option[listEntry]{crud.WithFilters(crud.Exact[listEntry]("city"))},
		DefaultFilters: map[string]string{"city": "1"},
	})
	base := flint.ResourceLink("entries")
	selection := base.Filters(crud.Key[int64]("city").Set(2), crud.Key[string](resource.Search).Set("A & B")).PerPage(5)
	cfg := panelConfig()
	cfg.BasePath = "/office"
	panel := flint.New(cfg, flint.Dashboard(), flint.CRUD(entries), flint.DashboardWidgets(
		dashboard.Metric("matching", "Matching").CountFrom(selection),
		dashboard.Metric("default", "Default").CountFrom(base),
	))
	app := laraveltest.New(t, appearanceAppOptions(t, panel, "count_from_"))
	execConnectionFixture(t, app.Context(),
		"CREATE TABLE list_entries (id INTEGER PRIMARY KEY, team TEXT, city INTEGER, name TEXT, active BOOLEAN)",
		"INSERT INTO list_entries VALUES (1,'other',2,'A & B',true),(2,'staff',1,'A & B',true),"+
			"(3,'staff',2,'A & B',false),(4,'staff',2,'other',true)",
		"WITH RECURSIVE seq(id) AS (VALUES(5) UNION ALL SELECT id+1 FROM seq WHERE id < 16) "+
			"INSERT INTO list_entries SELECT id,'staff',2,'A & B',true FROM seq")
	const path = "/office/entries?filter.city=2&filter.search=A+%26+B"
	const href = path + "&perPage=5"
	app.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.value", "12").AssertProp("dashboardWidgets.0.metricUrl", href).
		AssertProp("dashboardWidgets.1.value", "1").AssertProp("dashboardWidgets.1.metricUrl", "/office/entries?view=~")
	app.Get("/office/entries?view=~").AssertOK().AssertProp("rows.0.id", "2").AssertProp("total", 1)
	next := href
	for page, size := range []int{5, 5, 2} {
		res := app.Get(next).AssertOK().AssertProp("total", 12).AssertProp("page", page+1)
		for i := range size {
			res.AssertProp(fmt.Sprintf("rows.%d.id", i), strconv.Itoa(5+page*5+i))
		}
		res.AssertPropMissing(fmt.Sprintf("rows.%d", size))
		if page < 2 {
			next = fmt.Sprintf("%s&page=%d", href, page+2)
			res.AssertProp("gridPager.next", next)
		} else {
			res.AssertPropMissing("gridPager.next")
		}
	}
	app.Get(href + "&filter.unknown=yes").AssertStatus(http.StatusBadRequest).AssertPropMissing("rows")
	execConnectionFixture(t, app.Context(), "UPDATE list_entries SET active=false WHERE id=5")
	app.Get(href).AssertOK().AssertProp("total", 11).AssertProp("rows.0.id", "6")
	app.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.value", "11")
	fieldPolicy = resource.AllFields().Hide("name")
	app.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.key", "default").AssertPropMissing("dashboardWidgets.1")
	app.Get(href).AssertStatus(http.StatusBadRequest).AssertPropMissing("rows")
	fieldPolicy = resource.AllFields()
	allowed = false
	app.Get(href).AssertStatus(http.StatusForbidden)
	app.Get("/office").AssertOK().AssertPropMissing("dashboardWidgets.0")
}

func TestDashboardCountFromValidation(t *testing.T) {
	t.Parallel()
	base := flint.ResourceLink("entries")
	const city crud.Key[int64] = "city"
	metric := dashboard.Metric("matches", "Matches")
	for _, link := range []flint.ResourceListLink{
		{},
		flint.ResourceLink("unknown"), base.Page(2), base.Cursor("x"), base.Filters(city.Set(1), city.Set(2)),
		base.Filters(crud.Key[string]("missing").Set("x")), base.Filters(crud.Key[string]("city").Set("wrong")),
		base.Filters(crud.Key[string](resource.Search).Set("   ")),
	} {
		entries := flint.CRUD(listEntryRegistration(nil, nil))
		widgets := flint.DashboardWidgets(metric.CountFrom(link))
		assertStartupError(t, flint.New(panelConfig(), flint.Dashboard(), entries, widgets), "dashboard widget")
	}
	if flint.DashboardWidgets(metric.ForResource("entries").CountFrom(base)).Validate() == nil {
		t.Error("accepted a second resource declaration")
	}
}

func TestDashboardCountFromTypedList(t *testing.T) {
	t.Parallel()
	const target = "/office/tasks?view=~"
	var queries []string
	total := 0
	tasks := flint.Resource[listEntry]{
		Key: "entries", Title: "Tasks",
		Scope:     flint.AllRows[listEntry],
		Authorize: func(context.Context, resource.Operation, *listEntry) error { return nil },
		Fields:    []flint.Field{fields.Text("name", "Name")},
	}
	tasks.Routes.List = flint.Route{Path: "/tasks"}
	tasks.Handlers.List = func(_ context.Context, q resource.Query) (datagrid.Page[listEntry], error) {
		if q.Page != 1 || q.PageURL == nil || q.View != "~" {
			return datagrid.Page[listEntry]{}, resource.ErrInvalidQuery
		}
		queries = append(queries, q.PageURL.String())
		return datagrid.Page[listEntry]{Page: 1, PageSize: 10, Total: total}, nil
	}
	cfg := panelConfig()
	cfg.BasePath = "/office"
	metric := dashboard.Metric("matching", "Matching").CountFrom(flint.ResourceLink("entries"))
	panel := flint.New(cfg, flint.Dashboard(), flint.CRUD(flint.Model(tasks)), flint.DashboardWidgets(metric))
	app := laraveltest.New(t, appearanceAppOptions(t, panel, "count_typed_"))
	app.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.value", "0").AssertProp("dashboardWidgets.0.metricUrl", target)
	app.Get(target).AssertOK().AssertProp("total", 0)
	if len(queries) != 2 || queries[0] != target || queries[1] != target {
		t.Fatalf("expected same selection, got %v", queries)
	}
	total = -1
	app.Get("/office").AssertOK().AssertPropMissing("dashboardWidgets.0")
}
