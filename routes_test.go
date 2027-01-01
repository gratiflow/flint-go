package flint_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/urls"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/form"
	"github.com/gratiflow/flint-go/resource"
)

func TestNamedPanelTargets(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	for _, base := range []string{"/", "/office", "/staff/desk"} {
		t.Run(base, func(t *testing.T) {
			cfg := panelConfig()
			cfg.BasePath, cfg.ClientFS = base, nil
			list := func(r *web.Request) *web.Response {
				edit := flint.To(r, "notes.edit", 3)
				const relative = "/notes/3/edit?filter=a%26b&page=2"
				if edit.Path() != relative || edit.URL() != flint.PanelURL(r, relative) {
					t.Errorf("unexpected target %q %q", edit.Path(), edit.URL())
				}
				if got := flint.To(r, "notes.edit", "id", 5, "page", 9).Path(); got != "/notes/5/edit?filter=a%26b&page=9" {
					t.Errorf("explicit parameter was lost in %q", got)
				}
				for _, target := range []flint.RouteTarget{
					flint.To(r, "missing"), flint.To(r, "host.other"), flint.To(r, "notes.edit"),
					flint.To(r, "notes.edit", ".."), flint.To(r, "notes.edit", "a/b"),
				} {
					if target.Path() != "" || target.URL() != "" {
						t.Errorf("unexpected link %q", target.URL())
					}
				}
				return flint.RenderGrid(r, flint.Grid{
					Columns: []flint.GridColumn{{Key: "name", Label: "Name"}},
					Rows: []flint.GridRow{{ID: "3", Values: map[string]any{}, Actions: []flint.GridAction{
						edit.Action("edit", "Edit"), flint.To(r, "notes.remove", 3).Action("delete", "Remove"),
					}}},
				})
			}
			editor := func(r *web.Request) *web.Response {
				return flint.To(r, "notes.update", r.PathValue("id")).RenderForm(form.Form{
					Fields: []form.Field{form.Text("name", "Name")},
				})
			}
			visible := func(r *web.Request) error {
				if r.Header.Get("X-Child-Only") != "" {
					return resource.ErrForbidden
				}
				return nil
			}
			module := flint.Module{ID: "notes", Routes: flint.Prefix("/notes",
				flint.Get("/", list).Policy(visible).Menu("notes", "Notes").Renders(flint.GridPage).KeepQuery("page", "filter"),
				flint.Get("/{id}/edit", editor).Name("notes.edit").Child("notes", "notes.edit", "Edit").Renders(flint.FormPage),
				flint.Patch("/{id}", testRoute).Name("notes.update"),
				flint.Delete("/{id}", testRoute).Name("notes.remove"),
			)}
			p := flint.New(cfg, flint.Shell(module)...)
			app := laraveltest.New(t, laravel.Options{
				Packages: []laravel.Package{p},
				Routes: laravel.Routes{Web: func(router *routing.Router, _ *config.Config) {
					router.Get("/other", testRoute).Name("host.other")
				}},
			})
			const input = "?page=2&filter=a%26b&token=abc&back=https://example.test"
			app.Get(p.URL("/notes")+input).AssertOK().AssertInertia(flint.GridPage).
				AssertProp("grid.rows.0.actions.0.url", p.URL("/notes/3/edit?filter=a%26b&page=2")).
				AssertPropMissing("grid.rows.0.actions.0.method").
				AssertProp("grid.rows.0.actions.1.url", p.URL("/notes/3")).
				AssertProp("grid.rows.0.actions.1.method", "DELETE")
			target := p.URL("/notes/3/edit") + input
			back := p.URL("/notes?filter=a%26b&page=2")
			app.Get(target).AssertOK().AssertInertia(flint.FormPage).
				AssertProp("form.url", p.URL("/notes/3")).AssertProp("form.method", "PATCH").
				AssertProp("form.back.url", back).AssertProp("breadcrumbs.1.url", back).
				AssertProp("navigation.1.url", p.URL("/notes")).AssertProp("activeUrl", p.URL("/notes"))
			child := app.WithHeader("X-Child-Only", "1").Get(target).AssertOK().AssertInertia(flint.FormPage).
				AssertProp("form.back.url", p.URL("/"))
			if !strings.Contains(html.UnescapeString(child.Body), `["panel","PATCH","`+p.URL("/notes/{id}")+`"`) {
				t.Fatal("the independently authorized editor cannot reach its save route")
			}
		})
	}
}

func TestFetchToNamedTargets(t *testing.T) {
	cfg := panelConfig()
	other := flint.New(cfg)
	probe := func(r *web.Request) *web.Response {
		for _, tc := range []struct {
			name   string
			params []any
			want   string
		}{
			{"reports.show", []any{"id", 7, "q", "a&b"}, "/reports/7?q=a%26b"},
			{"reports.show", []any{"draft"}, "/reports/draft"}, // Where belongs to Laravel.
			{"orders.store", []any{7}, "/orders/7"},
			{"bare.save", nil, "/bare-save"},
			{"tenant.home", []any{"north"}, "/home"},
			{"tags", nil, "/tags"},
			{"tags", []any{"café"}, "/tags/caf%C3%A9"},
			{"files", []any{"one/two"}, "/files/one/two"},
			{"", nil, ""},
			{"missing", nil, ""},
			{"panel.probe", nil, ""},
			{"host.other", nil, ""},
			{"foreign", nil, ""},
			{"foreign.bare", nil, ""},
			{"conflict", nil, ""},
			{"multiple", nil, ""},
			{"read.write", nil, ""},
			{"any", nil, ""},
			{"options", nil, ""},
			{"sync.apply", nil, ""},
			{"tasks.history", nil, ""},
			{"reviews.list", nil, ""},
			{"tenant.home", []any{"south"}, ""},
			{"offsite", nil, ""},
			{"reports.show", nil, ""},
			{"reports.show", []any{".."}, ""},
			{"reports.show", []any{"a/b"}, ""},
			{"reports.show", []any{"%2e%2e"}, ""},
			{"reports.show", []any{`a\b`}, ""},
			{"files", []any{"one/../two"}, ""},
			{"files", []any{"one//two"}, ""},
			{"reports.show", []any{42}, ""},        // Denied static route.
			{"orders.store", []any{"archive"}, ""}, // Same scope, different handlers.
			{"orders.archive", nil, ""},
			{"orders.store", []any{"pay"}, ""}, // Site and host.
			{"orders.pay", nil, ""},
			{"orders.store", []any{"all"}, ""},    // Unnamed Any on the current domain.
			{"orders.store", []any{"hidden"}, ""}, // Bare ungranted route.
			{"tags", []any{"popular"}, ""},        // Literal encoded in the route table.
			{"files", []any{"private/doc"}, ""},
		} {
			got := flint.FetchTo(r, tc.name, tc.params...)
			if got.Path() != tc.want || got.URL() != tc.want || tc.want == "" && got != (flint.RouteTarget{}) {
				t.Errorf("FetchTo(%q, %v) = %q, %q, want %q", tc.name, tc.params, got.Path(), got.URL(), tc.want)
			}
		}
		if got := flint.To(r, "orders.store", 7); got != (flint.RouteTarget{}) {
			t.Errorf("To resolved an application grant: %q", got.URL())
		}
		return web.NoContent()
	}
	panel := flint.New(cfg, flint.Module{ID: "probe", Routes: []flint.Route{
		flint.Get("/probe", probe).Name("panel.probe").API(),
	}})
	deny := func(*web.Request) *web.Response {
		t.Error("resolving or refusing a target must not dispatch its handler")
		return web.NoContent()
	}
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel},
		Routes: laravel.Routes{
			Web: func(r *routing.Router, _ *config.Config) {
				r.Get("/other", deny).Name("host.other")
				r.Get("/foreign", deny).Name("foreign").Middleware(other.FetchRoutes())
				r.Get("/reports/42", deny)
				r.Get("/tags/%70opular", deny)
				r.Get("/files/private/{id}", deny)
				// These are ordinary wildcard routes, despite the parameter name.
				r.Post("/sync/{fallback...}", deny)
				r.Get("/tasks/{fallback...}", deny).Name("tasks.catchall")
				r.Get("/reviews/{fallback...}", deny)
				r.Domain("{team}.example.test").Any("/orders/all", deny)
				r.Domain("south.example.test").Post("/orders/7", deny)
				r.Get("/orders/7", deny)
				r.Middleware(panel.FetchRoutes()).Group(func(g *routing.Router) {
					g.Get("/reports/{id}", deny).Name("reports.show").Where("id", routing.Number)
					g.Post("/orders/{id}", deny).Name("orders.store")
					g.Post("/orders/archive", deny).Name("orders.archive")
					g.Post("/sync/apply", deny).Name("sync.apply")
					g.Get("/tasks/history", deny).Name("tasks.history")
					g.Get("/reviews/list", deny).Name("reviews.list")
					g.Domain("{team}.example.test").Get("/home", deny).Name("tenant.home")
					g.Domain("north.example.test.evil").Get("/away", deny).Name("offsite")
					g.Get("/conflict", deny).Name("conflict").Middleware(panel.FetchRoutes(flint.WithSiteSession()))
					g.Match([]string{"POST", "PATCH"}, "/multiple", deny).Name("multiple")
					g.Match([]string{"GET", "PATCH"}, "/read-write", deny).Name("read.write")
					g.Any("/any", deny).Name("any")
					g.Options("/options", deny).Name("options")
					g.Get("/tags/{slug?}", deny).Name("tags")
					g.Get("/files/{path...}", deny).Name("files")
				})
				r.Post("/orders/pay", deny).Name("orders.pay").Middleware(panel.FetchRoutes(flint.WithSiteSession()))
				r.Get("/outside", func(r *web.Request) *web.Response {
					if flint.FetchTo(r, "reports.show", 7) != (flint.RouteTarget{}) {
						t.Error("resolved a target outside panel request context")
					}
					return web.NoContent()
				})
				r.Fallback(deny)
			},
			Bare: func(r *routing.Router, _ *config.Config) {
				r.Post("/orders/hidden", deny)
				r.Post("/bare", deny).Name("foreign.bare").Middleware(other.FetchRoutes())
				r.Post("/bare-save", deny).Name("bare.save").Middleware(panel.FetchRoutes())
			},
		},
	})
	const origin = "https://north.example.test:8443"
	app.Get(origin + "/admin/probe").AssertNoContent()
	app.Get(origin + "/outside").AssertNoContent()
	app.WithHeader("X-Flint-Fetch", "host").WithHeader("X-Flint-Fetch-Method", "GET").
		Get(origin + "/reports/draft").AssertForbidden()
	app.WithHeader("X-Flint-Fetch", "host").WithHeader("X-Flint-Fetch-Method", "POST").
		PostJSON(origin+"/bare", nil).AssertForbidden()
}

func TestHostRoutesUseLaravelNamesAndPolicies(t *testing.T) {
	for _, base := range []string{"/", "/staff/desk"} {
		t.Run(base, func(t *testing.T) {
			cfg := panelConfig()
			cfg.BasePath = base
			allowed := func(r *web.Request) error {
				if r.Header.Get("X-Office") != "7" {
					return resource.ErrForbidden
				}
				return nil
			}
			var shares, calls int
			module := flint.Module{
				ID:         "office",
				Navigation: []flint.Navigation{flint.MenuGroup("reports", "Reports")},
				Share: func(*web.Request, *flint.PanelState) error {
					shares++
					return nil
				},
				Routes: flint.Prefix("/sales",
					flint.Inertia("/", "Host/Report").Name("office.reports").Menu("sales", "Sales").Under("reports").Icon("document"),
					flint.Inertia("/{id}/detail", "Host/Private").Name("office.detail"),
					flint.Get("/{id}/totals", func(r *web.Request) *web.Response {
						calls++
						return web.JSON(map[string]string{"id": r.PathValue("id"), "route": r.Route().Name})
					}).Name("office.totals").API().WithMiddleware(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
						if r.PathValue("id") != "5" {
							return web.Abort(http.StatusNotFound)
						}
						return next(r)
					})),
				).Policy(allowed),
			}
			p := flint.New(cfg, flint.Shell(module)...)
			app := laraveltest.New(t, laravel.Options{
				Packages: []laravel.Package{p},
				Routes: laravel.Routes{Web: func(router *routing.Router, _ *config.Config) {
					router.Get("/host", func(r *web.Request) *web.Response {
						target, err := urls.Route(r, "office.detail", 5)
						if err != nil {
							return web.Fail(err)
						}
						u, err := url.Parse(target)
						if err != nil {
							return web.Fail(err)
						}
						return web.JSON(map[string]string{"path": u.Path})
					})
					router.Get("/open", func(*web.Request) *web.Response { return web.RedirectRoute("office.reports") })
				}},
			})
			app.GetJSON("/host").AssertOK().AssertJSONPath("path", p.URL("/sales/5/detail"))
			app.Get(p.URL("/")).AssertOK().AssertInertia("Flint/Dashboard").AssertPropMissing("navigationGroups").
				AssertPropMissing("navigation.1").AssertPropMissing("searchItems.1")
			app.Get(p.URL("/sales")).AssertStatus(http.StatusForbidden)
			app.Get(p.URL("/sales/5/detail")).AssertStatus(http.StatusForbidden)
			staff := app.WithHeader("X-Office", "7")
			staff.Get("/open").AssertOK().AssertInertia("Host/Report").
				AssertProp("navigationGroups.0.id", "reports").AssertProp("navigation.1.parent", "reports").
				AssertProp("navigation.1.icon", "document").AssertProp("searchItems.1.url", p.URL("/sales"))
			staff.Get(p.URL("/sales/5/detail")).AssertOK().AssertInertia("Host/Private")
			before := shares
			app.GetJSON(p.URL("/sales/5/totals")).AssertStatus(http.StatusForbidden)
			staff.Get(p.URL("/sales/8/totals")).AssertNotFound()
			staff.Get(p.URL("/sales/5/totals")).AssertOK().AssertJSONPath("route", "office.totals").AssertJSONPath("id", "5")
			if shares != before || calls != 1 {
				t.Fatalf("data route ran %d shares and %d handlers", shares-before, calls)
			}
		})
	}
}

func TestRouteGroupsKeepEachPermission(t *testing.T) {
	cfg := panelConfig()
	cfg.ResolvePrincipal = func(r *web.Request) (flint.Principal, bool, error) {
		subject := r.Header.Get("X-Test-Subject")
		return flint.Principal{Namespace: "staff", Subject: subject}, subject != "", nil
	}
	source := &accessFixtureSource{snapshot: access.Snapshot{Generation: 1}}
	for _, user := range []struct {
		id   string
		keys []string
	}{
		{"viewer", []string{"reports.view"}},
		{"editor", []string{"reports.edit"}},
		{"both", []string{"reports.view", "reports.edit"}},
	} {
		who := flint.Principal{Namespace: "staff", Subject: user.id}
		source.snapshot.Members = append(source.snapshot.Members, who)
		source.snapshot.Roles = append(source.snapshot.Roles, access.Role{ID: user.id, Name: user.id, Permissions: user.keys})
		source.snapshot.Assignments = append(source.snapshot.Assignments, access.Assignment{Principal: who, RoleID: user.id})
	}
	calls := 0
	save := func(r *web.Request) *web.Response {
		calls++
		if !flint.Can(r.Context(), "reports.edit") || !flint.Can(r.Context(), "reports.view") || flint.Can(r.Context(), "missing") {
			t.Error("permission helper disagrees with the request")
		}
		return web.NoContent()
	}
	base := flint.Prefix("/reports",
		flint.Inertia("/", "Host/Report").Menu("reports", "Reports"),
		flint.Inertia("/edit", "Host/Private").Menu("edit", "Edit").Can("reports.edit"),
		flint.Patch("/", save).Can("reports.edit"),
	)
	module := flint.Module{ID: "reports", Routes: base.Can("reports.view")}
	if base[0].Permission != "" || flint.Can(context.Background(), "reports.view") {
		t.Fatal("group changed the original routes or allowed a missing decision")
	}
	panel := flint.New(cfg, access.Module(access.Config{Source: source, Headless: true, RefreshInterval: time.Hour}), module)
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(panel.Access().Stop)
	waitForAccess(t, panel)
	for _, key := range []string{"reports.view", "reports.edit"} {
		if !slices.Contains(panel.Access().Permissions(), key) {
			t.Fatalf("missing permission %s", key)
		}
	}
	app.GetJSON("/admin/reports").AssertStatus(http.StatusUnauthorized)
	for _, id := range []string{"viewer", "editor"} {
		client := app.WithHeader("X-Test-Subject", id)
		client.Get("/admin").AssertOK().AssertDontSee("Host/Private").AssertDontSee("/admin/reports/edit")
		client.Get("/admin/reports/edit").AssertStatus(http.StatusForbidden)
		client.PatchJSON("/admin/reports", nil).AssertStatus(http.StatusForbidden)
	}
	both := app.WithHeader("X-Test-Subject", "both")
	both.Get("/admin").AssertOK().AssertSee("/admin/reports/edit")
	both.Get("/admin/reports/edit").AssertOK().AssertInertia("Host/Private")
	both.PatchJSON("/admin/reports", nil).AssertStatus(http.StatusNoContent)
	if calls != 1 {
		t.Fatalf("write handler ran %d times", calls)
	}
}

func TestSalesPermissionRevocation(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	actor := flint.Principal{Namespace: "test", Subject: "operator"}
	source := &changingAccessSource{}
	set := func(generation uint64, permissions ...string) {
		source.current.Store(&access.Snapshot{
			Generation: generation, Members: []flint.Principal{actor},
			Roles:       []access.Role{{ID: "staff", Name: "Staff", Permissions: permissions}},
			Assignments: []access.Assignment{{Principal: actor, RoleID: "staff"}},
		})
	}
	set(1, "sales.view", "sales.export")
	var pages, exports int
	index := func(*web.Request) *web.Response { pages++; return web.NoContent() }
	export := func(*web.Request) *web.Response { exports++; return web.NoContent() }
	routes := flint.Prefix("/sales",
		flint.Get("/", index).Renders(flint.InfoPage).Menu("sales", "Sales"),
		flint.Post("/export", export).Can("sales.export").API(),
	).Can("sales.view")
	cfg := panelConfig()
	cfg.ClientFS = nil
	cfg.BasePath = "/office"
	panel := flint.New(cfg, access.Module(access.Config{Source: source, Headless: true}),
		flint.Module{ID: "sales", Routes: routes})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(panel.Access().Stop)
	waitAccessGeneration(t, panel, 1)
	const sales = "/office/sales"
	app.Get("/office").AssertOK().AssertSee(sales)
	app.Get(sales).AssertNoContent()
	app.PostJSON(sales+"/export", nil).AssertNoContent()
	set(2, "sales.export")
	if err := panel.Access().NotifyChange(app.Context(), 2); err != nil {
		t.Fatal(err)
	}
	waitAccessGeneration(t, panel, 2)
	app.Get("/office").AssertOK().AssertDontSee(sales)
	app.Get(sales).AssertForbidden()
	app.PostJSON(sales+"/export", nil).AssertForbidden()
	if pages != 1 || exports != 1 {
		t.Fatalf("handlers called after sales.view revocation: pages=%d, exports=%d", pages, exports)
	}
}

func TestInvalidHostRouteDeclarations(t *testing.T) {
	base := flint.Get("/reports", testRoute)
	cleared := base.Can("reports.view")
	cleared.Permission = ""
	for _, tc := range []struct {
		route flint.Route
		want  string
	}{
		{base.Name(""), "route name"},
		{base.Name("flint.admin.invitation"), "reserved route name"},
		{base.Name("admin.sales").Name("another"), "repeated"},
		{base.Can("").Can("reports.view"), "nonempty permission"},
		{cleared, "nonempty permission"},
		{base.Policy(nil), "nil policy"},
		{base.WithMiddleware(nil), "middleware entry cannot be nil"},
		{base.Renders(" "), "one nonempty component"},
		{base.Renders("Host/Missing"), "requires page"},
		{base.API().Renders("Host/Report"), "API route"},
		{base.API().Menu("foo", "Foo"), "API route"},
		{base.Under("foo"), "menu entry"},
		{base.Icon("document"), "visible menu"},
		{base.KeepQuery("page"), "static GET"},
		{base.Menu("sales", "Sales").KeepQuery(), "at least one key"},
		{base.Menu("sales", "Sales").KeepQuery(" "), "invalid KeepQuery"},
		{flint.Get("/foo/../bar", testRoute), "invalid or reserved route"},
		{flint.Get("/reports?active=1", testRoute), "invalid or reserved route"},
		{flint.Get("/reports/{?}", testRoute), "invalid or reserved route"},
		{flint.Get("/reports/{id??}", testRoute), "invalid or reserved route"},
	} {
		assertStartupError(t, flint.New(panelConfig(), flint.Module{ID: "orders", Routes: []flint.Route{tc.route}}), tc.want)
	}
	assertStartupError(t, flint.New(panelConfig(), flint.Module{ID: "orders", Routes: []flint.Route{
		base.Name("host.report"), flint.Post("/reports", testRoute).Name("host.report"),
	}}), "host.report")
	assertStartupError(t, flint.New(panelConfig(),
		flint.Module{ID: "orders", Routes: []flint.Route{base.Renders("Host/Report")}},
		flint.Module{ID: "invoices", Routes: []flint.Route{flint.Inertia("/invoices", "Host/Report")}},
	), "Host/Report")
}

func TestGroupPolicyRunsBeforeRecordChecks(t *testing.T) {
	calls := 0
	group := flint.Prefix("/sales", flint.Get("/{id?}", testRoute).API().Policy(func(*web.Request) error {
		calls++
		return resource.ErrNotFound
	})).Policy(func(r *web.Request) error {
		if r.Header.Get("X-Team") != "example" {
			return resource.ErrForbidden
		}
		return nil
	})
	mod := flint.Module{ID: "reports", Routes: group, Share: func(*web.Request, *flint.PanelState) error {
		t.Fatal("an API response must not build the shared layout")
		return nil
	}}
	panel := flint.New(panelConfig(), mod)
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	app.Get("/admin/sales").AssertStatus(http.StatusForbidden)
	app.GetJSON("/admin/sales/7").AssertStatus(http.StatusForbidden)
	app.WithHeader("X-Team", "example").Get("/admin/sales/7").AssertNotFound()
	if calls != 1 {
		t.Fatalf("expected a record check for the authorized team only, got %d", calls)
	}
}

func TestRouteCopiesKeepTheirOwnOptions(t *testing.T) {
	base := flint.Inertia("/reports", "Host/Report").Menu("reports", "Reports")
	other := base.Icon("document").Under("group")
	wrap := func(r *web.Request, next web.Next) *web.Response { return next(r) }
	guarded := other.WithMiddleware(web.MiddlewareFunc(wrap))
	if len(base.Middleware) != 0 || len(other.Middleware) != 0 || len(guarded.Middleware) != 1 {
		t.Fatal("mutated source middleware")
	}
	panel := flint.New(panelConfig(), flint.Module{ID: "host", Routes: []flint.Route{base}})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	app.Get("/admin/reports").AssertOK().AssertInertia("Host/Report").AssertPropMissing("navigation.1.icon")
}
