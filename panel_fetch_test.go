package flint_test

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/form"
	"github.com/gratiflow/flint-go/resource"
)

type fetchNoteInput struct {
	Title string `json:"title"`
}

func (input *fetchNoteInput) Rules() validation.Rules {
	return validation.For(input, rule.Field(&input.Title, rule.Required, rule.Min(3)))
}

func fetchScreenConfig(base string) flint.Config {
	cfg := panelConfig()
	cfg.BasePath = base
	files, _ := cfg.ClientFS.(fstest.MapFS)
	manifest := files["flint-manifest.json"]
	pages := `"Flint/Root", "` + flint.GridPage + `", "` + flint.FormPage + `"`
	manifest.Data = []byte(strings.Replace(string(manifest.Data), `"Flint/Root"`, pages, 1))
	return cfg
}

func fetchNoteGrid(action flint.GridAction) flint.Grid {
	return flint.Grid{
		Title:   "Notes",
		Columns: []flint.GridColumn{{Key: "title", Label: "Title"}},
		Rows: []flint.GridRow{{
			ID: "7", Values: map[string]any{"title": "Draft"}, Actions: []flint.GridAction{action},
		}},
	}
}

func fetchNoteScreens() flint.Module {
	list := flint.Get("/notes", func(r *web.Request) *web.Response {
		action := flint.FetchTo(r, "host.archive", 7).Action("archive", "Archive")
		action.Body = map[string]string{"title": "Archived"}
		return flint.RenderGrid(r, fetchNoteGrid(action))
	}).Menu("notes", "Notes").Renders(flint.GridPage)
	edit := flint.Get("/notes/{id}/edit", func(r *web.Request) *web.Response {
		return flint.FetchTo(r, "site.update", r.PathValue("id")).RenderForm(form.Form{
			Fields: []form.Field{form.Text("title", "Title")},
		})
	}).Child("notes", "notes.edit", "Edit note").Renders(flint.FormPage)
	return flint.Module{ID: "notes", Routes: []flint.Route{list, edit}}
}

func fetchNoteRoutes(panel *flint.Panel, update, archive web.Handler) laravel.Routes {
	return laravel.Routes{
		Web: func(r *routing.Router, _ *config.Config) {
			r.Patch("/records/{id}", update).Where("id", routing.Number).Name("site.update").
				Middleware(panel.FetchRoutes(flint.WithSiteSession()))
		},
		API: func(r *routing.Router, _ *config.Config) {
			r.Post("/records/{id}/archive", archive).Name("host.archive").Middleware(panel.FetchRoutes())
		},
	}
}

func TestDoctorRouteDeclarationsAndRequestPolicy(t *testing.T) {
	cfg := panelConfig()
	role := "reader"
	cfg.ResolvePrincipal = func(*web.Request) (flint.Principal, bool, error) {
		return flint.Principal{Namespace: "test", Subject: role}, true, nil
	}
	checks, calls := 0, 0
	handler := func(*web.Request) *web.Response {
		calls++
		return web.NoContent()
	}
	policy := func(r *web.Request) error {
		checks++
		if principal, ok := flint.PrincipalFrom(r); !ok || principal.Subject != "editor" {
			return resource.ErrForbidden
		}
		return nil
	}
	panel := flint.New(cfg, flint.Module{ID: "scope", Routes: []flint.Route{
		flint.Get("/probe", handler).Name("probe").API().Policy(policy),
	}})
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel}, Routes: fetchNoteRoutes(panel, handler, handler),
		Drivers: []db.Driver{sqlite.Driver},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	app.Command("flint:doctor --json --require-route=GET:probe " +
		"--require-fetch=site:PATCH:site.update --require-fetch=host:POST:host.archive").AssertSuccessful()
	for _, arg := range []string{
		"--require-route=POST:probe", "--require-fetch=host:PATCH:site.update",
		"--require-fetch=site:POST:site.update", "--require-fetch=host:GET:probe",
	} {
		app.Command("flint:doctor --json " + arg).AssertExitCode(1)
	}
	if checks != 0 || calls != 0 {
		t.Fatal("doctor executed request code")
	}
	app.Get(panel.URL("/probe")).AssertForbidden()
	role = "editor"
	app.Get(panel.URL("/probe")).AssertStatus(http.StatusNoContent)
	if checks != 2 || calls != 1 {
		t.Fatalf("got %d decisions and %d handler calls", checks, calls)
	}
}

func TestPanelFetchStandaloneTargets(t *testing.T) {
	for _, base := range []string{"/office", "/staff/desk", "/"} {
		t.Run(base, func(t *testing.T) {
			panel := flint.New(fetchScreenConfig(base), fetchNoteScreens())
			var updated, archived string
			update := func(r *web.Request) *web.Response {
				input, err := r.Validate[fetchNoteInput]()
				if err != nil {
					return web.Fail(err)
				}
				updated = r.PathValue("id") + ":" + input.Title
				return web.JSON(map[string]string{"updated": updated})
			}
			archive := func(r *web.Request) *web.Response {
				input, err := r.Validate[fetchNoteInput]()
				if err != nil {
					return web.Fail(err)
				}
				archived = r.PathValue("id") + ":" + input.Title
				return web.NoContent()
			}
			app := laraveltest.New(t, laravel.Options{
				Packages: []laravel.Package{panel}, Routes: fetchNoteRoutes(panel, update, archive),
			})
			const saveURL, archiveURL = "/records/7", "/api/records/7/archive"
			app.Get(panel.URL("/notes/7/edit")).AssertOK().AssertInertia(flint.FormPage).
				AssertProp("form.method", "PATCH").AssertProp("form.url", saveURL).AssertProp("form.fetchScope", "site").
				AssertProp("form.title", "Edit note").AssertProp("form.back.url", panel.URL("/notes"))
			app.Get(panel.URL("/notes")).AssertOK().AssertInertia(flint.GridPage).
				AssertProp("grid.rows.0.actions.0.method", "POST").AssertProp("grid.rows.0.actions.0.url", archiveURL).
				AssertProp("grid.rows.0.actions.0.fetchScope", "host").AssertProp("grid.rows.0.actions.0.body.title", "Archived")

			// Remove webtest's same-origin shortcut to exercise Laravel's real cookie/token check.
			site := app.WithHeader("Sec-Fetch-Site", "").WithHeader("X-Flint-Fetch", "site").
				WithHeader("X-Flint-Fetch-Method", "PATCH")
			site.PatchJSON(saveURL, nil).AssertForbidden().AssertHeader("X-CSRF-Error", "token-mismatch")
			token, ok := app.Cookie("XSRF-TOKEN")
			if !ok {
				t.Fatal("missing Laravel XSRF cookie")
			}
			site = site.WithHeader("X-XSRF-TOKEN", token)
			site.WithHeader("X-Flint-Fetch", "host").PatchJSON(saveURL, nil).AssertForbidden()
			site.WithHeader("X-Flint-Fetch-Method", "PUT").PatchJSON(saveURL, nil).AssertForbidden()
			site.PatchJSON(saveURL, fetchNoteInput{Title: "ab"}).AssertUnprocessable().AssertInvalid("title")
			host := app.WithHeader("X-Flint-Fetch", "host").WithHeader("X-Flint-Fetch-Method", "POST")
			host.WithHeader("X-Flint-Fetch", "site").PostJSON(archiveURL, nil).AssertForbidden()
			host.PostJSON(archiveURL, nil).AssertUnprocessable().AssertInvalid("title")
			if updated != "" || archived != "" {
				t.Fatalf("rejected requests performed writes: %q, %q", updated, archived)
			}
			site.PatchJSON(saveURL, fetchNoteInput{Title: "New"}).AssertOK().AssertJSONPath("updated", "7:New")
			host.PostJSON(archiveURL, fetchNoteInput{Title: "Archived"}).AssertNoContent()
			if updated != "7:New" || archived != "7:Archived" {
				t.Fatalf("wrong handlers or route parameters: %q, %q", updated, archived)
			}
		})
	}
}

func TestPanelFetchReadOnlyPreview(t *testing.T) {
	cfg := fetchScreenConfig("/office")
	owner := flint.Principal{Namespace: "test", Subject: "operator"}
	source := &accessFixtureSource{snapshot: access.Snapshot{
		Generation: 1, Members: []flint.Principal{owner}, Superusers: []flint.Principal{owner},
		Roles: []access.Role{{ID: "reader", Name: "Reader", Permissions: []string{"notes.view"}}},
	}}
	links := flint.Get("/links", func(r *web.Request) *web.Response {
		target := flint.FetchTo(r, "site.update", 7)
		return web.JSON(map[string]string{"path": target.Path(), "url": target.URL()})
	}).API()
	screens := fetchNoteScreens()
	screens.Routes = append(screens.Routes, links)
	for i, route := range screens.Routes {
		route.ReadOnlyView = true
		screens.Routes[i] = route.Can("notes.view")
	}
	panel := flint.New(cfg, access.Module(access.Config{Headless: true, Source: source}), flint.RolePreview(), screens)
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel}, Routes: fetchNoteRoutes(panel, testRoute, testRoute),
	})
	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(panel.Access().Stop)
	waitForAccess(t, panel)
	app.GetJSON("/office/links").AssertOK().AssertJSONPath("path", "/records/7").AssertJSONPath("url", "/records/7")
	app.Get("/office/notes").AssertOK().AssertProp("grid.rows.0.actions.0.url", "/api/records/7/archive")
	redirect := app.WithoutRedirects().Get("/office/access/preview?role=reader").AssertStatus(http.StatusFound)
	preview := redirect.Header.Get("Location")
	app.GetJSON(preview+"/links").AssertOK().AssertJSONPath("path", "").AssertJSONPath("url", "")
	app.Get(preview + "/notes/7/edit").AssertForbidden()
	app.Get(preview+"/notes").AssertOK().AssertProp("grid.rows.0.id", "7").AssertPropMissing("grid.rows.0.actions")
}

func TestPanelFetchRoutes(t *testing.T) {
	for _, base := range []string{"/", "/office"} {
		for _, order := range []string{"static-first", "group-first"} {
			t.Run(base+"/"+order, func(t *testing.T) {
				checkFetchMount(t, base, order)
			})
		}
	}
}

func checkFetchMount(t *testing.T, base, order string) {
	t.Helper()
	cfg := panelConfig()
	cfg.BasePath = base
	panel := flint.New(cfg)
	other := flint.New(cfg)
	foreign := 0
	deny := func(*web.Request) *web.Response {
		foreign++
		return web.Text("ordinary site")
	}
	allow := func(*web.Request) *web.Response { return web.Text("allowed") }
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel},
		Routes: laravel.Routes{
			Web: func(r *routing.Router, _ *config.Config) {
				static := func() { r.Get("/reports/42", deny) }
				if order == "static-first" {
					static()
				}
				r.Prefix("/reports").Middleware(panel.FetchRoutes()).Group(func(group *routing.Router) {
					group.Get("/{id}", allow).Where("id", routing.Number)
					group.Prefix("/recent").Group(func(nested *routing.Router) {
						nested.Get("/active", allow)
						nested.Get("/conflict", deny).Middleware(panel.FetchRoutes(flint.WithSiteSession()))
						nested.Get("/hidden", deny).Without(panel.FetchRoutes())
					})
				})
				if order == "group-first" {
					static()
				}
				r.Post("/reports/7", deny)
				r.Post("/save", allow).Middleware(panel.FetchRoutes())
				r.Get("/profile", allow).Name("site.profile").Middleware(panel.FetchRoutes(flint.WithSiteSession()))
				r.Get("/elsewhere", deny).Middleware(other.FetchRoutes())
				r.Middleware(panel.FetchRoutes()).Group(func(group *routing.Router) {
					group.Get("/conflicting", deny).Middleware(panel.FetchRoutes(flint.WithSiteSession()))
				})
				r.Fallback(deny)
			},
			Bare: func(r *routing.Router, _ *config.Config) {
				r.Delete("/save", deny)
			},
			API: func(r *routing.Router, _ *config.Config) {
				r.Match([]string{"GET", "PATCH"}, "/me", allow).Middleware(panel.FetchRoutes())
				r.Any("/things", allow).Middleware(panel.FetchRoutes())
			},
		},
	})
	body := html.UnescapeString(app.Get(base).AssertOK().Body)
	for _, want := range []string{
		`name="flint-fetch"`,
		`["panel","GET HEAD","` + base + `","`,
		`["host","GET HEAD","/reports/{id}"`,
		`["host","GET HEAD","/reports/recent/active"`,
		`["site","GET HEAD","/profile"`,
		`["","GET HEAD","/reports/42"`,
		`["","GET HEAD","/elsewhere"`,
		`["","GET HEAD","/conflicting"`,
		`["host","GET HEAD PATCH","/api/me"`,
		`["host","","/api/things"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("manifest missing %s", want)
		}
	}
	for _, unexpected := range []string{`"host","GET HEAD","/reports/recent/hidden"`, `"host","GET HEAD","/elsewhere"`} {
		if strings.Contains(body, unexpected) {
			t.Errorf("unexpected grant %s", unexpected)
		}
	}
	client := app.WithHeader("X-Flint-Fetch", "host").WithHeader("X-Flint-Fetch-Method", "GET")
	client.Get("/reports/7").AssertOK().AssertSee("allowed")
	client.Get("/reports/recent/active").AssertOK()
	client.WithHeader("X-Flint-Fetch-Method", "HEAD").Head("/reports/7").AssertOK()
	client.Get("/api/me").AssertOK()
	client.Get("/api/things").AssertOK()
	for _, path := range []string{
		"/reports/42", "/reports/draft", "/reports/recent/hidden", "/reports/recent/conflict",
		"/elsewhere", "/conflicting", "/profile", base,
	} {
		client.Get(path).AssertStatus(http.StatusForbidden)
	}
	post := client.WithHeader("X-Flint-Fetch-Method", "POST")
	post.PostJSON("/reports/7", nil).AssertStatus(http.StatusForbidden)
	post.Post("/save", nil).AssertOK().AssertSee("allowed")
	post.WithHeader("X-HTTP-Method-Override", "DELETE").Post("/save", nil).AssertStatus(http.StatusForbidden)
	post.Post("/save?_method=DELETE", nil).AssertStatus(http.StatusForbidden)
	post.Post("/save", url.Values{"_method": {"DELETE"}}).AssertStatus(http.StatusForbidden)
	client.WithHeader("X-Flint-Fetch", "site").Get("/profile").AssertOK()
	client.WithHeader("X-Flint-Fetch", "panel").Get("/reports/7").AssertStatus(http.StatusForbidden)
	if foreign != 0 {
		t.Fatalf("%d unrelated handlers ran", foreign)
	}
	app.Get("/reports/42").AssertOK().AssertSee("ordinary site")
}

func TestFetchDocumentUsesNavigationWithoutCallingRecordPolicies(t *testing.T) {
	checks := 0
	deny := func(*web.Request) error { return resource.ErrForbidden }
	handler := func(*web.Request) *web.Response { return web.NoContent() }
	callback := flint.Get("/letters/callback", handler)
	callback.Destination = "mail"
	panel := flint.New(panelConfig(), flint.Module{ID: "letters", Routes: []flint.Route{
		flint.Get("/letters", handler).Menu("mail", "Mail").Renders("Host/Report").Policy(deny),
		callback,
		flint.Post("/letters", handler),
		flint.Post("/letters/recalculate", handler),
		flint.Post("/letters/{id}/reply", handler).API().Policy(func(*web.Request) error {
			checks++
			return nil
		}),
	}})
	app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{panel}})
	body := html.UnescapeString(app.Get("/admin").AssertOK().Body)
	for _, path := range []string{"/letters", "/letters/recalculate", "/letters/{id}/reply"} {
		if !strings.Contains(body, `["panel","POST","/admin`+path+`"`) {
			t.Errorf("missing independent POST %s", path)
		}
	}
	if checks != 0 || strings.Contains(body, "/admin/letters/callback") || strings.Contains(body, `"GET HEAD","/admin/letters"`) {
		t.Fatalf("incorrect route projection, %d record policy calls", checks)
	}
	app.PostJSON("/admin/letters/1/reply", nil).AssertStatus(http.StatusNoContent)
	if checks != 1 {
		t.Fatalf("wanted one policy decision on the actual request, got %d", checks)
	}
}
