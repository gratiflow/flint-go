//go:build !flintfast

package flint_test

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/form"
)

func TestStandaloneFetchBindings(t *testing.T) {
	grid := func(r *web.Request) *web.Response {
		target := flint.FetchTo(r, r.PathValue("name"), 7)
		if r.PathValue("name") == "show" && target.URL() != "/records/7" {
			t.Errorf("GET should resolve before rejecting it as a grid action, got %q", target.URL())
		}
		action := target.Action("run", "Run")
		switch r.URL.Query().Get("change") {
		case "url":
			action.Path = "/records/8"
		case "method":
			action.Method = http.MethodDelete
		case "link":
			action.Method = ""
		case "links":
			page := fetchNoteGrid(action)
			page.Links = []flint.GridAction{action}
			return flint.RenderGrid(r, page)
		case "input":
			action = flint.GridAction{}
			data := `{"key":"run","label":"Run","method":"PUT","url":"/records/7","fetchScope":"site"}`
			if err := json.Unmarshal([]byte(data), &action); err != nil {
				t.Fatal(err)
			}
		}
		if change := r.URL.Query().Get("change"); change == "url" || change == "method" || change == "link" {
			if _, err := json.Marshal(action); err == nil {
				t.Error("marshaled a modified application binding")
			}
		}
		return flint.RenderGrid(r, fetchNoteGrid(action))
	}
	edit := func(r *web.Request) *web.Response {
		return flint.FetchTo(r, r.PathValue("name"), 7).RenderForm(form.Form{
			Title: "Edit", Fields: []form.Field{form.Text("name", "Name")},
		})
	}
	panel := flint.New(fetchScreenConfig("/office"), flint.Module{ID: "notes", Routes: []flint.Route{
		flint.Get("/grid/{name}", grid).Renders(flint.GridPage),
		flint.Get("/edit/{name}", edit).Renders(flint.FormPage),
	}})
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel},
		Routes: laravel.Routes{
			Web: func(r *routing.Router, _ *config.Config) {
				r = r.Middleware(panel.FetchRoutes(flint.WithSiteSession()))
				r.Get("/records/{id}", testRoute).Name("show")
				r.Put("/records/{id}", testRoute).Name("save")
				r.Delete("/records/{id}", testRoute).Name("remove")
			},
			API: func(r *routing.Router, _ *config.Config) {
				r.Put("/records/{id}", testRoute).Name("update").Middleware(panel.FetchRoutes())
			},
		},
	})
	app.Get("/office/grid/save").AssertOK().AssertProp("grid.rows.0.actions.0.fetchScope", "site").
		AssertProp("grid.rows.0.actions.0.method", "PUT").AssertProp("grid.rows.0.actions.0.url", "/records/7")
	app.Get("/office/grid/remove").AssertOK().AssertProp("grid.rows.0.actions.0.method", "DELETE")
	app.Get("/office/grid/save?change=input").AssertOK().AssertPropMissing("grid.rows.0.actions.0.fetchScope").
		AssertProp("grid.rows.0.actions.0.url", "/office/records/7")
	app.Get("/office/edit/save").AssertOK().AssertProp("form.method", "PUT").AssertProp("form.fetchScope", "site")
	app.Get("/office/edit/update").AssertOK().AssertProp("form.url", "/api/records/7").AssertProp("form.fetchScope", "host")
	for _, path := range []string{
		"grid/show", "grid/missing", "edit/show", "edit/remove", "edit/missing",
		"grid/save?change=url", "grid/save?change=method", "grid/save?change=link", "grid/save?change=links",
	} {
		app.Get("/office/" + path).AssertStatus(http.StatusInternalServerError)
	}
}

func TestStandaloneFetchIndependentSessions(t *testing.T) {
	// At the root mount both cookies reach a site request. Only the site's
	// session and CSRF token may authorize a site-scoped form submission.
	const origin = "https://staff.example.test"
	panel := flint.New(flint.Config{BasePath: "/"}, adminauth.Module(), fetchNoteScreens())
	update := func(r *web.Request) *web.Response {
		return web.JSON(map[string]any{"account": r.Session().Get("account")})
	}
	archive := func(r *web.Request) *web.Response {
		if r.HasSession() || r.Header.Get("Cookie") != "" || r.Header.Get("X-Flint-Session-Binding") != "" {
			t.Error("stateless API request gained session credentials")
		}
		return web.NoContent()
	}
	routes := fetchNoteRoutes(panel, update, archive)
	registerWeb := routes.Web
	routes.Web = func(r *routing.Router, c *config.Config) {
		registerWeb(r, c)
		r.Get("/site", func(r *web.Request) *web.Response {
			r.Session().Put("account", "site-user")
			return web.NoContent()
		})
	}
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{panel}, Routes: routes,
	}, laraveltest.Env(map[string]string{
		"APP_URL": origin, "DATABASE_URL": "sqlite::memory:", "DB_MAX_CONNECTIONS": "1", "BCRYPT_ROUNDS": "4",
	}))
	const email, password = "admin@example.test", "independent-test-password"
	app.Command("migrate --force").AssertSuccessful()
	app.Command("flint:admin:create "+email, laraveltest.Answer("Administrator password", password),
		laraveltest.Answer("Repeat the administrator password", password)).AssertSuccessful()
	client := app.WithoutRedirects()
	client.Get(origin + "/site").AssertNoContent()
	siteToken, ok := client.Cookie("XSRF-TOKEN")
	if !ok {
		t.Fatal("site did not issue an XSRF cookie")
	}
	login := client.Get(origin + "/login").AssertOK()
	client.Post(origin+"/login", url.Values{
		"email": {email}, "password": {password}, "_token": {login.Request.Session().Token()},
	}).AssertRedirect("/")
	page := client.Get(origin+"/notes/7/edit").AssertOK().AssertProp("form.fetchScope", "site")
	if !strings.Contains(html.UnescapeString(page.Body), `"independent":true`) {
		t.Fatal("the fetch manifest lost the independent session boundary")
	}
	site := client.WithHeader("X-Flint-Fetch", "site").WithHeader("X-Flint-Fetch-Method", "PATCH").
		WithHeader("Sec-Fetch-Site", "")
	site.WithHeader("X-CSRF-TOKEN", page.Request.Session().Token()).PatchJSON(origin+"/records/7", nil).
		AssertForbidden().AssertHeader("X-CSRF-Error", "token-mismatch")
	site.WithHeader("X-XSRF-TOKEN", siteToken).PatchJSON(origin+"/records/7", nil).
		AssertOK().AssertJSONPath("account", "site-user")
	client.Get(origin+"/notes").AssertOK().AssertProp("grid.rows.0.actions.0.fetchScope", "host")
	// Match the SDK's credentials: omit for a host grant under independent login.
	app.NewBrowser().WithHeader("X-Flint-Fetch", "host").WithHeader("X-Flint-Fetch-Method", "POST").
		PostJSON(origin+"/api/records/7/archive", nil).AssertNoContent()
}

func TestStandaloneScreens(t *testing.T) {
	cfg := panelConfig()
	cfg.BasePath, cfg.ClientFS = "/office", nil
	grid := flint.Grid{
		Title: "Notes", Tooltip: "Team notes", EmptyLabel: "No notes", Next: "/notes?page=2",
		Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
		Links:   []flint.GridAction{{Key: "create", Label: "Create", Path: "/notes/new", Tooltip: "New draft"}},
		Rows: []flint.GridRow{{
			ID: "3", Values: map[string]any{"title": "Draft"},
			Actions: []flint.GridAction{
				{Key: "edit", Label: "Edit", Path: "/notes/3/edit", Tooltip: "Edit draft"},
				{Key: "archive", Label: "Archive", Icon: "trash", Overflow: true, Path: "/notes/3", Method: http.MethodDelete},
			},
		}},
	}
	index := func(r *web.Request) *web.Response { return flint.RenderGrid(r, grid) }
	editor := func(r *web.Request) *web.Response {
		return flint.RenderForm(r, http.MethodPut, "/notes/"+r.PathValue("id"), form.Form{
			Title: "Edit note", Submit: "Save", Fields: []form.Field{form.Text("title", "Title")},
		})
	}
	notes := flint.Module{ID: "notes", Routes: flint.Prefix("/notes",
		flint.Get("/", index).Renders(flint.GridPage).Menu("notes", "Notes"),
		flint.Get("/{id}/edit", editor).Renders(flint.FormPage).Child("notes", "notes.edit", "Edit"),
		flint.Put("/{id}", func(r *web.Request) *web.Response { return web.JSON(r.PathValue("id")) }),
	)}
	extra := flint.Module{ID: "favorites", Routes: []flint.Route{
		flint.Get("/favorites", index).Renders(flint.GridPage),
		flint.Get("/quick/{id}", editor).Renders(flint.FormPage),
	}}
	panel := flint.New(cfg, flint.Sidebar(), flint.Breadcrumbs(), notes, extra)
	// Opting in existing application routes must not retarget a relative
	// form or grid command, even when the path and method match exactly.
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel},
		Routes: laravel.Routes{Web: func(r *routing.Router, _ *config.Config) {
			r.Put("/notes/{id}", testRoute).Name("site.update").Middleware(panel.FetchRoutes(flint.WithSiteSession()))
			r.Delete("/notes/{id}", testRoute).Name("host.remove").Middleware(panel.FetchRoutes())
		}},
	})
	for _, path := range []string{"/office/notes", "/office/favorites"} {
		app.Get(path).AssertOK().AssertInertia(flint.GridPage).AssertPropMissing("resource").
			AssertPropMissing("grid.selection").AssertProp("grid.next", "/office/notes?page=2").
			AssertProp("grid.links.0.url", "/office/notes/new").
			AssertProp("grid.tooltip", "Team notes").AssertProp("grid.links.0.tooltip", "New draft").
			AssertProp("grid.rows.0.actions.0.tooltip", "Edit draft").
			AssertProp("grid.rows.0.actions.0.url", "/office/notes/3/edit").
			AssertProp("grid.rows.0.actions.1.url", "/office/notes/3").
			AssertPropMissing("grid.rows.0.actions.1.fetchScope").
			AssertProp("grid.rows.0.actions.1.icon", "trash").AssertProp("grid.rows.0.actions.1.overflow", true).
			AssertProp("navigation.1.id", "notes").AssertPropMissing("navigation.2")
	}
	app.Get("/office/notes/3/edit").AssertOK().AssertInertia(flint.FormPage).AssertPropMissing("resource").
		AssertProp("form.method", "PUT").AssertProp("form.url", "/office/notes/3").AssertPropMissing("form.fetchScope").
		AssertProp("form.values.title", "").
		AssertProp("form.back.url", "/office/notes").AssertProp("breadcrumbs.2.id", "notes.edit")
	app.PutJSON("/office/notes/3", struct{}{}).AssertOK()
	app.Get("/admin/notes").AssertNotFound()
}

func TestStandaloneGridSummaryUsesProjectedColumns(t *testing.T) {
	data, err := os.ReadFile("testdata/sdk-consumer/readonly.json")
	if err != nil {
		t.Fatal(err)
	}
	var readOnly flint.GridRow
	if err := json.Unmarshal(data, &readOnly); err != nil {
		t.Fatal(err)
	}
	cfg := panelConfig()
	cfg.ClientFS = nil
	grid := flint.Grid{
		Title:   "Report",
		Columns: []flint.GridColumn{{Key: "title", Label: "Title", Tooltip: "Note name"}, {Key: "date", Label: "Date", Sortable: true}},
		Rows: []flint.GridRow{{
			ID: "1", Values: map[string]any{"date": "Today", "title": "Draft", "private": "secret"},
			FieldTooltips: map[string]string{"title": "Unpublished", "private": "secret annotation"},
		}, readOnly},
	}
	index := func(r *web.Request) *web.Response { return flint.RenderGrid(r, grid) }
	panel := flint.New(cfg, flint.Module{ID: "summary", Routes: []flint.Route{flint.Get("/report", index).Renders(flint.GridPage)}})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	const path = "/admin/report"
	app.Get(path).AssertOK().AssertPropMissing("grid.summaryFields")
	grid.SummaryFields = []string{"date"}
	app.Get(path).AssertOK().AssertProp("grid.summaryFields.0", "date").
		AssertProp("grid.rows.0.values.title", "Draft").AssertPropMissing("grid.rows.0.values.private").
		AssertProp("grid.columns.0.tooltip", "Note name").
		AssertProp("grid.rows.0.fieldTooltips.title", "Unpublished").
		AssertPropMissing("grid.rows.0.fieldTooltips.private").AssertPropMissing("grid.rows.1.fieldTooltips").
		AssertProp("grid.rows.1.values.title", "Archived draft").AssertPropMissing("grid.rows.1.actions")
	for _, fields := range [][]string{{"private"}, {"date", "date"}, {""}} {
		grid.SummaryFields = fields
		app.Get(path).AssertStatus(http.StatusInternalServerError)
	}
}

func TestStandaloneScreenDefaults(t *testing.T) {
	cfg := panelConfig()
	cfg.ClientFS = nil
	values := map[string]any{"title": "Draft", "internal": "not shared"}
	index := func(r *web.Request) *web.Response {
		return flint.RenderGrid(r, flint.Grid{
			Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
			Rows:    []flint.GridRow{{ID: "1", Values: values}},
		})
	}
	create := func(r *web.Request) *web.Response {
		return flint.RenderForm(r, http.MethodPost, "/notes", form.Form{
			Fields: []form.Field{form.Text("title", "Title")},
		})
	}
	// Navigation metadata works even without the sidebar or breadcrumbs module.
	panel := flint.New(cfg, flint.Module{ID: "notes", Routes: flint.Prefix("/notes",
		flint.Get("/", index).Renders(flint.GridPage).WithNavigation(flint.Navigation{
			ID: "notes", Title: "Notes", Titles: map[string]string{"ru": "Заметки"},
		}),
		flint.Get("/new", create).Renders(flint.FormPage).Child("notes", "notes.new", "New note"),
		flint.Get("/untitled", create).Renders(flint.FormPage),
		flint.Get("/help", func(r *web.Request) *web.Response {
			return flint.Info(r, "", "Write a note.")
		}).Renders(flint.InfoPage).WithNavigation(flint.Navigation{
			ID: "notes.help", Title: "Help", Titles: map[string]string{"ru": "Справка"},
		}),
	)})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	app.Get("/admin/notes").AssertOK().AssertInertia(flint.GridPage).
		AssertProp("grid.title", "Notes").AssertProp("grid.titles.ru", "Заметки").
		AssertProp("grid.emptyLabel", "No records available yet.").
		AssertProp("grid.rows.0.values.title", "Draft").AssertPropMissing("grid.rows.0.values.internal")
	if values["internal"] != "not shared" {
		t.Fatal("projecting display values changed the caller's map")
	}
	app.Get("/admin/notes/new").AssertOK().AssertInertia(flint.FormPage).
		AssertProp("form.title", "New note").AssertProp("form.submit", "Save").
		AssertProp("form.back.url", "/admin/notes").AssertPropMissing("form.titles")
	app.Get("/admin/notes/untitled").AssertStatus(http.StatusInternalServerError)
	app.Get("/admin/notes/help").AssertOK().AssertInertia(flint.InfoPage).
		AssertProp("info.title", "Help").AssertProp("info.titles.ru", "Справка").AssertProp("info.body", "Write a note.")
}

func TestStandaloneRouteDeclarations(t *testing.T) {
	original := []flint.Route{flint.Post("/", testRoute), flint.Patch("/{id}", testRoute)}
	group := flint.Prefix("/notes", original...)
	if group[0].Path != "/notes" || group[1].Path != "/notes/{id}" || original[0].Path != "/" || original[1].Path != "/{id}" {
		t.Fatal("prefix must preserve the caller's routes and parameters")
	}
	for _, tc := range []struct {
		route flint.Route
		want  string
	}{
		{flint.Prefix("//invalid", original...)[0], "invalid or reserved route"},
		{flint.Prefix("/notes", flint.Get("relative", testRoute))[0], "invalid or reserved route"},
		{flint.Get("/notes", testRoute).Can(""), "nonempty permission"},
		{flint.Post("/notes", testRoute).Renders(flint.GridPage), "GET handler"},
		{flint.Get("/notes", nil).Renders(flint.FormPage), "GET handler"},
		{flint.Get("/notes", testRoute).Renders(flint.FormPage), "requires page"},
		{flint.Get("/notes", testRoute).Renders(flint.GridPage), "requires page"},
	} {
		panel := flint.New(panelConfig(), flint.Module{ID: "notes", Routes: []flint.Route{tc.route}})
		assertStartupError(t, panel, tc.want)
	}
}

func TestStandaloneInvalidTargets(t *testing.T) {
	cfg := panelConfig()
	cfg.ClientFS = nil
	var target string
	var overflow bool
	panel := flint.New(cfg, flint.Module{ID: "notes", Routes: []flint.Route{
		flint.Get("/new", func(r *web.Request) *web.Response {
			return flint.RenderForm(r, http.MethodPost, target, form.Form{
				Title: "Note", Submit: "Save", Fields: []form.Field{form.Text("title", "Title")},
			})
		}).Renders(flint.FormPage),
		flint.Get("/notes", func(r *web.Request) *web.Response {
			return flint.RenderGrid(r, flint.Grid{
				Title: "Notes", EmptyLabel: "Empty", Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
				Links: []flint.GridAction{{Key: "new", Label: "Create", Path: target, Overflow: overflow}},
			})
		}).Renders(flint.GridPage),
	}})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	invalid := []string{"//example.org", "https://example.org", "relative", "/../other", "/%2e%2e/other", "/x#frag", "/%5cfoo"}
	for _, target = range invalid {
		app.Get("/admin/new").AssertStatus(http.StatusInternalServerError)
		app.Get("/admin/notes").AssertStatus(http.StatusInternalServerError)
	}
	target, overflow = "/new", true
	app.Get("/admin/notes").AssertStatus(http.StatusInternalServerError)
}

func TestStandaloneGridSummariesAndValidation(t *testing.T) {
	t.Parallel()

	cfg := panelConfig()
	cfg.ClientFS = nil

	var grid flint.Grid
	var formMethod, formTarget string
	var formModel form.Form

	panel := flint.New(cfg, flint.Module{ID: "standalone.validation", Routes: []flint.Route{
		flint.Get("/grid", func(r *web.Request) *web.Response {
			return flint.RenderGrid(r, grid)
		}).Renders(flint.GridPage),
		flint.Get("/form", func(r *web.Request) *web.Response {
			return flint.RenderForm(r, formMethod, formTarget, formModel)
		}).Renders(flint.FormPage),
	}})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})

	// Summaries are projected strictly to declared columns; private keys are stripped.
	grid = flint.Grid{
		Title:   "Totals",
		Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
		Rows:    []flint.GridRow{{ID: "1", Values: map[string]any{"title": "Alpha"}}},
		Summaries: map[string][]datagrid.SummaryItem{
			"title":   {{Kind: "count", Label: "Count", Value: "1"}},
			"private": {{Kind: "sum", Label: "Hidden", Value: "99"}},
		},
	}
	app.Get("/admin/grid").AssertOK().
		AssertProp("grid.summaries.title.0.value", "1").
		AssertPropMissing("grid.summaries.private")

	// Invalid grid declarations fail closed with 500.
	invalidGrids := []flint.Grid{
		{Title: "", Columns: []flint.GridColumn{{Key: "title", Label: "Title"}}},
		{Title: "No cols"},
		{
			Title:   "Duplicate rows",
			Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
			Rows: []flint.GridRow{
				{ID: "1", Values: map[string]any{"title": "A"}},
				{ID: "1", Values: map[string]any{"title": "B"}},
			},
		},
		{
			Title:   "Invalid action method",
			Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
			Rows: []flint.GridRow{{
				ID:      "1",
				Values:  map[string]any{"title": "A"},
				Actions: []flint.GridAction{{Key: "bad", Label: "Bad", Path: "/x", Method: http.MethodGet}},
			}},
		},
	}
	for _, bad := range invalidGrids {
		grid = bad
		app.Get("/admin/grid").AssertStatus(http.StatusInternalServerError)
	}

	// Invalid form declaration (duplicate fields) fails closed with 500.
	formMethod, formTarget = http.MethodPost, "/items"
	formModel = form.Form{
		Title: "Bad",
		Fields: []form.Field{
			form.Text("dup", "One"),
			form.Text("dup", "Two"),
		},
	}
	app.Get("/admin/form").AssertStatus(http.StatusInternalServerError)
}
