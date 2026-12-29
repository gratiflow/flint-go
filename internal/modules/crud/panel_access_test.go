package crud_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/inspector"
	"github.com/gratiflow/flint-go/resource"
)

func TestDirectViewAppliesBothRoutePolicies(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.DirectView = true
	var listAllowed, showAllowed, guardAllowed bool
	var lists, shows, middleware int
	res.Routes.List = flint.Route{Path: "/work"}.Policy(func(*web.Request) error {
		if !listAllowed {
			return resource.ErrForbidden
		}
		return nil
	}).WithMiddleware(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		middleware++
		if !guardAllowed {
			return web.Abort(http.StatusLocked)
		}
		return next(r)
	}))
	res.Routes.Show = flint.Route{Path: "/read/{id}"}.Policy(func(*web.Request) error {
		if !showAllowed {
			return resource.ErrForbidden
		}
		return nil
	})
	res.Handlers.List = func(context.Context, resource.Query) (datagrid.Page[article], error) {
		lists++
		return datagrid.Page[article]{Page: 1, PageSize: 10}, nil
	}
	res.Handlers.Show = func(_ context.Context, row article) (article, error) {
		shows++
		return row, nil
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	const target = "/office/read/1"
	showAllowed = true
	c.Get("/office/work").AssertStatus(http.StatusForbidden)
	c.Get(target).AssertStatus(http.StatusForbidden)
	listAllowed, showAllowed = true, false
	c.Get(target).AssertStatus(http.StatusForbidden)
	showAllowed = true
	c.Get(target).AssertStatus(http.StatusLocked)
	if lists != 0 || shows != 0 || middleware != 1 {
		t.Fatalf("denied requests: lists=%d shows=%d middleware=%d", lists, shows, middleware)
	}
	guardAllowed = true
	c.Get(target).AssertOK().AssertProp("openRecord.id", "1")
	if lists != 1 || shows != 1 || middleware != 2 {
		t.Fatalf("allowed request: lists=%d shows=%d middleware=%d", lists, shows, middleware)
	}
}

func TestPanelRouteInspectorResource(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Routes = flint.ResourceRoutes{
		List:       flint.Route{Path: "/work"},
		Show:       flint.Route{Path: "/read/{id}"},
		EditForm:   flint.Route{Path: "/change/{id}"},
		CreateForm: flint.Route{Path: "/new"},
	}
	var seen inspector.Scope
	observe := flint.SQLInspectorModule(func(cfg *inspector.Config) {
		cfg.Default = &inspector.Settings{Mode: inspector.Basic}
		cfg.Authorize = func(_ *web.Request, s inspector.Scope) inspector.Access {
			seen = s
			return inspector.Access{}
		}
	})
	c := articlePanelClient(t, nil, flint.CRUD(flint.Model(res)), observe)
	seedActionArticles(t, c)
	for path, template := range map[string]string{
		"/work": "/work", "/read/1": "/read/{id}", "/change/1": "/change/{id}", "/new": "/new",
	} {
		seen = inspector.Scope{}
		c.Get("/office" + path).AssertOK()
		if seen.Resource != "articles" || seen.Page != template {
			t.Errorf("wrong inspector scope for %s: %+v", path, seen)
		}
	}
}

func TestPanelRouteRestrictedDocuments(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Presentation.LazyDetail = true
	res.Fields[0].HideOnIndex = true
	hidden := func(*web.Request) *web.Response {
		t.Fatal("custom document must not run")
		return nil
	}
	res.Routes.Show = flint.Get("/read/{id}", hidden)
	res.Routes.CreateForm = flint.Get("/new", hidden)
	res.Routes.EditForm = flint.Get("/change/{id}", hidden)
	c := articlePanelClient(t, &access.Config{Source: &relationAccess{}}, flint.CRUD(flint.Model(res)), flint.RolePreview())
	startArticleAccess(t, c)
	seedActionArticles(t, c)
	c.Get(articlesPath).AssertOK().AssertProp("rows.0.viewUrl", "/office/read/1").
		AssertProp("resource.createUrl", "/office/new").AssertProp("rows.0.editUrl", "/office/change/1")
	base := "/office/access/preview/view/articles/" + base64.RawURLEncoding.EncodeToString([]byte("/office"))
	c.Get(base+"/articles").AssertOK().AssertPropMissing("rows.0.viewUrl").
		AssertPropMissing("rows.0.detailUrl").AssertPropMissing("rows.0.values.title").
		AssertPropMissing("rows.0.editUrl").AssertProp("resource.canCreate", false).
		AssertProp("rows.0.viewMode", "unavailable")
	c.Get(base + "/read/1").AssertStatus(http.StatusNotFound)
}

func startArticleAccess(t *testing.T, c *laraveltest.Client) {
	t.Helper()
	panel := flint.From(c.Context())
	if err := panel.Access().Start(c.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(panel.Access().Stop)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := panel.Access().WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPanelShowScopesStoredRow(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Scope = flint.AllRows[article]
	res.AccessScopes = func(_ context.Context, row article) ([]access.ScopeRef, error) {
		if row.TeamID != 1 {
			return nil, resource.ErrForbidden
		}
		return []access.ScopeRef{{Kind: "team", ID: "first"}}, nil
	}
	res.AccessScopeQuery = func(context.Context, []access.ScopeRef) (*db.Query, error) {
		return nil, resource.ErrForbidden
	}
	var calls int
	res.Handlers.Show = func(_ context.Context, row article) (article, error) {
		calls++
		return article{ID: row.ID, Name: "Display only"}, nil
	}
	c := articlePanelClient(t, &access.Config{Source: articleRoles{}}, flint.CRUD(flint.Model(res)))
	startArticleAccess(t, c)
	seedActionArticles(t, c)
	c.Get(articlesPath+"/1/view").AssertOK().AssertProp("record.values.title", "Display only")
	c.Get(articlesPath + "/3/view").AssertStatus(http.StatusNotFound)
	if calls != 1 {
		t.Fatalf("show handler called %d times", calls)
	}
}
