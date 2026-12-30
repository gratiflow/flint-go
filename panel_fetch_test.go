package flint_test

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
)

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
