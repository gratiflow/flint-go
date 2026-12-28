package api_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
)

type sessionUser struct {
	ID            int64
	Email         string
	Password      string
	RememberToken *string
}

func (sessionUser) TableName() string         { return "users" }
func (u sessionUser) AuthIdentifier() string  { return strconv.FormatInt(u.ID, 10) }
func (u sessionUser) AuthPassword() string    { return u.Password }
func (sessionUser) AuthRememberToken() string { return "" }

func statefulApp(t *testing.T, user sessionUser) *laraveltest.Client {
	t.Helper()
	cfg := articleAPI()
	cfg.Publications = cfg.Publications[:1]
	cfg.Publications[0].Authenticate = api.LaravelToken
	cfg.Publications[0].Endpoints = []api.Endpoint{{
		Kind: api.CustomRead, Key: "summary", Fields: []string{"name"},
		Handle: func(_ context.Context, row api.Record) (map[string]any, error) { return row.Values, nil },
	}}
	cfg.Publications[0].Guest = []api.Operation{api.List}
	cfg.Publications[0].Authorize = func(ctx context.Context, op api.Operation) error {
		caller, ok := api.Current(ctx)
		if !ok && op == api.List {
			return nil
		}
		if caller.Principal == (flint.Principal{Namespace: "laravel", Subject: user.AuthIdentifier()}) &&
			slices.Contains(caller.Scopes, "read") {
			return nil
		}
		return resource.ErrForbidden
	}
	cfg.Publications = append(cfg.Publications, api.Publication{
		Name: "partner", Resource: "articles", Path: "/partner", List: []string{"name"},
		Guest:          []api.Operation{api.List},
		HasCredentials: func(r *web.Request) bool { return len(r.Header.Values("X-API-Key")) > 0 },
		Authenticate: func(r *web.Request) (api.Identity, error) {
			if r.Header.Get("X-API-Key") != "shop" {
				return api.Identity{}, api.ErrUnauthenticated
			}
			return api.Identity{Principal: flint.Principal{Namespace: "partner", Subject: user.AuthIdentifier()}}, nil
		},
		Authorize: func(context.Context, api.Operation) error { return nil },
	})
	return statefulServer(t, user, cfg)
}

func statefulServer(t *testing.T, user sessionUser, cfg api.Config) *laraveltest.Client {
	t.Helper()
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{server}, Drivers: []db.Driver{sqlite.Driver},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[sessionUser]{})
			m.StatefulAPI = true
			m.Tokens = true
		},
		Routes: laravel.Routes{
			Web: func(router *routing.Router, _ *config.Config) {
				router.Post("/login", func(r *web.Request) *web.Response {
					if err := auth.Login(r, &user, false); err != nil {
						return web.Fail(err)
					}
					return web.NoContent()
				})
			},
			API: func(router *routing.Router, _ *config.Config) {
				router.Get("/session", func(r *web.Request) *web.Response {
					_, err := api.LaravelToken(r)
					return web.JSON(map[string]any{"user": auth.ID(r), "tokenRejected": errors.Is(err, api.ErrUnauthenticated)})
				})
			},
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "memory"}))
	for _, sql := range []string{
		"CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT, password TEXT, remember_token TEXT)",
		"INSERT INTO users VALUES (1, 'user@example.test', '', NULL)",
		"CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)",
		"INSERT INTO articles VALUES (1, 'Atlas', 'alice', 'active', '', '', 1)",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := auth.CreateTokensTable(app.Context()); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestHostCredentialsCannotMixWithLaravelPrincipal(t *testing.T) {
	t.Parallel()
	user := sessionUser{ID: 1, Email: "user@example.test"}
	app := statefulApp(t, user)
	const path = "/api/partner"
	app.WithHeader("X-API-Key", "shop").GetJSON(path).AssertOK()
	app.PostJSON("/login", nil).AssertNoContent()
	app.WithHeader("X-API-Key", "shop").GetJSON(path).AssertUnauthorized()
	token, err := auth.CreateToken(app.Context(), &user, "catalog", auth.WithScopes("read"))
	if err != nil {
		t.Fatal(err)
	}
	app.WithHeader("X-API-Key", "shop").WithToken(token.PlainText()).GetJSON(path).AssertUnauthorized()
}

func TestStatefulAPISeparatesSessionGuestAndToken(t *testing.T) {
	t.Parallel()
	user := sessionUser{ID: 1, Email: "user@example.test"}
	app := statefulApp(t, user)
	app.GetJSON("/api/catalog").AssertOK().AssertJSONPath("items.0.name", "Atlas")
	app.PostJSON("/login", nil).AssertNoContent()
	app.GetJSON("/api/session").AssertOK().AssertJSONPath("user", "1").AssertJSONPath("tokenRejected", true)
	app.GetJSON("/api/catalog").AssertUnauthorized().AssertDontSee("Atlas")
	app.GetJSON("/api/catalog/1").AssertUnauthorized().AssertDontSee("Atlas")
	token, err := auth.CreateToken(app.Context(), &user, "Catalog", auth.WithScopes("read"))
	if err != nil {
		t.Fatal(err)
	}
	client := app.WithToken(token.PlainText())
	client.GetJSON("/api/catalog/1").AssertOK().AssertJSONPath("data.name", "Atlas")
	const summary = "/api/catalog/1/-/custom-read.summary"
	client.GetJSON(summary).AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONMissingPath("data.status")
	if err := token.Token.Revoke(app.Context()); err != nil {
		t.Fatal(err)
	}
	client.GetJSON("/api/catalog/1").AssertUnauthorized()
	client.GetJSON(summary).AssertUnauthorized()
	client.GetJSON("/api/catalog").AssertUnauthorized()
	app.NewBrowser().GetJSON("/api/catalog").AssertOK()
}

func TestGuestOperationRecognizesHostCredentials(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	p := &cfg.Publications[0]
	p.HasCredentials = func(r *web.Request) bool {
		return len(r.Header.Values("X-API-Key")) > 0
	}
	p.Authenticate = func(r *web.Request) (api.Identity, error) {
		if len(r.Header.Values("Authorization")) != 0 || r.Header.Get("X-API-Key") != "partner" {
			return api.Identity{}, api.ErrUnauthenticated
		}
		return api.Identity{Principal: flint.Principal{Namespace: "partners", Subject: "shop"}}, nil
	}
	p.Authorize = func(ctx context.Context, op api.Operation) error {
		if caller, ok := api.Current(ctx); ok && caller.Principal.Subject == "shop" && op == api.Detail {
			return resource.ErrForbidden
		}
		return nil
	}
	app := newApp(t, cfg)
	const path = "/api/catalog/1"
	app.GetJSON(path).AssertOK()
	app.WithHeader("X-API-Key", "partner").GetJSON("/api/catalog").AssertOK()
	app.WithHeader("X-API-Key", "partner").GetJSON(path).AssertForbidden()
	app.WithHeader("X-API-Key", "bad").GetJSON(path).AssertUnauthorized()
	app.WithHeader("X-API-Key", "").GetJSON(path).AssertUnauthorized()
	app.WithToken("invalid").GetJSON(path).AssertUnauthorized()
}

func TestPublicationCanDenyGuests(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	cfg.Publications[0].Authorize = func(ctx context.Context, op api.Operation) error {
		if _, ok := api.Current(ctx); ok || op != api.List {
			return resource.ErrForbidden
		}
		return nil
	}
	app := newApp(t, cfg)
	app.GetJSON("/api/catalog").AssertOK()
	app.GetJSON("/api/catalog/1").AssertForbidden().AssertDontSee("Atlas")
}

func TestRowDenialAppliesToListAndDetail(t *testing.T) {
	t.Parallel()
	var revoked atomic.Bool
	res := articles()
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 3 && revoked.Load() {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg := articleAPI()
	cfg.Resources[0] = flint.Model(res)
	app := newApp(t, cfg)
	app.GetJSON("/api/catalog").AssertOK().AssertSee("Beacon")
	app.GetJSON("/api/catalog/3").AssertOK().AssertJSONPath("data.name", "Beacon")
	revoked.Store(true)
	app.GetJSON("/api/catalog").AssertForbidden().AssertDontSee("Beacon").AssertDontSee("Atlas")
	app.GetJSON("/api/catalog/3").AssertForbidden().AssertDontSee("Beacon")
	app.GetJSON("/api/catalog/1").AssertOK().AssertJSONPath("data.name", "Atlas")
}

func TestMutationPublicationRequiresRevision(t *testing.T) {
	t.Parallel()
	res := articles()
	res.Concurrency = flint.Concurrency{LastWriteWins: true}
	cfg := articleAPI()
	cfg.Resources[0] = flint.Model(res)
	p := &cfg.Publications[1]
	p.Update, p.Delete = nil, false
	if _, err := api.New(cfg); err != nil {
		t.Fatal(err)
	}
	p.Update = []string{"name"}
	if _, err := api.New(cfg); err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("unversioned update: %v", err)
	}
	p.Update, p.Delete = nil, true
	if _, err := api.New(cfg); err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("unversioned delete: %v", err)
	}
}

type articleAccess struct{ revoked bool }

func (a articleAccess) Grants(_ context.Context, key string) ([]access.ScopeRef, error) {
	if a.revoked || key != flint.ResourcePermission("articles", resource.List) {
		return []access.ScopeRef{}, nil
	}
	return []access.ScopeRef{{Kind: "owner", ID: "alice"}}, nil
}

func (a articleAccess) Check(ctx context.Context, key string, scopes ...access.ScopeRef) error {
	grants, err := a.Grants(ctx, key)
	if err != nil {
		return err
	}
	for _, grant := range grants {
		if slices.Contains(scopes, grant) {
			return nil
		}
	}
	return resource.ErrForbidden
}

func TestResourceScopesRequireFreshHostDecision(t *testing.T) {
	t.Parallel()
	res := articles()
	res.Scope = flint.AllRows[article]
	res.AccessScopes = func(_ context.Context, row article) ([]access.ScopeRef, error) {
		return []access.ScopeRef{{Kind: "owner", ID: row.Owner}}, nil
	}
	res.AccessScopeQuery = func(_ context.Context, grants []access.ScopeRef) (*db.Query, error) {
		if len(grants) != 1 || grants[0].Kind != "owner" {
			return nil, resource.ErrForbidden
		}
		return db.Table("articles AS allowed").WhereColumn("allowed.id", "=", "articles.id").
			WhereEq("allowed.owner", grants[0].ID), nil
	}
	cfg := articleAPI()
	cfg.Resources[0] = flint.Model(res)
	var revoked atomic.Bool
	bound := cfg.Publications[1]
	bound.Name, bound.Path = "scoped", "/scoped"
	bound.Authorize = func(context.Context, api.Operation) error { return nil }
	bound.BindAccess = func(ctx context.Context) (context.Context, error) {
		identity, ok := api.Current(ctx)
		if !ok || identity.Principal.Subject != "alice" {
			return nil, resource.ErrForbidden
		}
		return api.WithAccess(ctx, articleAccess{revoked: revoked.Load()}), nil
	}
	cfg.Publications = append(cfg.Publications, bound)
	app := newApp(t, cfg)
	app.GetJSON("/api/catalog").AssertForbidden()
	alice := app.WithToken("alice")
	alice.GetJSON("/api/workspace").AssertForbidden()
	alice.GetJSON("/api/workspace/1").AssertForbidden()
	alice.GetJSON("/api/scoped").AssertOK().AssertJSONCount("items", 3).AssertDontSee("Beacon")
	alice.GetJSON("/api/scoped/1").AssertOK().AssertJSONPath("data.name", "Atlas")
	alice.GetJSON("/api/scoped/3").AssertNotFound()
	revoked.Store(true)
	alice.GetJSON("/api/scoped").AssertForbidden().AssertDontSee("Atlas")
	alice.GetJSON("/api/scoped/1").AssertForbidden().AssertDontSee("Atlas")
}

type previewDecision struct{}

func (previewDecision) AllowsMutation() bool { return false }
func (previewDecision) Grants(context.Context, string) ([]access.ScopeRef, error) {
	return []access.ScopeRef{{}}, nil
}
func (previewDecision) Check(context.Context, string, ...access.ScopeRef) error { return nil }

func TestReadOnlyDecisionCannotMutateResources(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	cfg.Publications[1].BindAccess = func(ctx context.Context) (context.Context, error) {
		return api.WithAccess(ctx, previewDecision{}), nil
	}
	app := newApp(t, cfg)
	alice := app.WithToken("alice")
	const path = "/api/workspace/2"
	alice.GetJSON(path).AssertOK()
	alice.PostJSON("/api/workspace", map[string]any{"values": map[string]string{"name": "New"}}).AssertForbidden()
	alice.PatchJSON(path, map[string]any{"revision": "1", "values": map[string]string{"name": "New"}}).AssertForbidden()
	alice.WithHeader("If-Match", `"1"`).DeleteJSON(path).AssertForbidden()
	alice.GetJSON(path).AssertOK().AssertJSONPath("data.name", "Sketch").AssertJSONPath("revision", "1")
	alice.GetJSON("/api/workspace").AssertOK().AssertJSONCount("items", 3)
}
