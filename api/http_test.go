package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type article struct {
	ID       int64  `db:"id,pk"`
	Name     string `db:"name"`
	Owner    string `db:"owner"`
	Status   string `db:"status"`
	Note     string `db:"note"`
	Budget   string `db:"budget"`
	Revision int64  `db:"revision"`
}

func (article) TableName() string { return "articles" }

func owner(ctx context.Context) string {
	if actor, ok := flint.PrincipalFrom(ctx); ok && actor.Namespace == "users" {
		return actor.Subject
	}
	return "incoming"
}

func articles() flint.Resource[article] {
	return flint.Resource[article]{
		Key: "articles", Title: "Articles", Concurrency: flint.Revision("revision"),
		Fields: []flint.Field{
			fields.Integer("id", "ID"),
			fields.Text("name", "Name", fields.Editable(), fields.Required(), fields.Searchable(), fields.Sortable()),
			fields.Text("owner", "Owner", fields.Searchable()),
			fields.Text("status", "Status", fields.Editable(), fields.Filterable()),
			fields.Text("note", "Note", fields.Editable()),
			fields.Text("budget", "Budget", fields.Editable()),
		},
		Scope: func(ctx context.Context, q *model.Builder[article]) *model.Builder[article] {
			if api.PublicationName(ctx) == "catalog" {
				return q.WhereEq("status", "active")
			}
			return q.WhereEq("owner", owner(ctx))
		},
		Authorize: func(ctx context.Context, op resource.Operation, row *article) error {
			if api.PublicationName(ctx) == "" || (op == resource.Delete && row != nil && row.Status == "active") {
				return resource.ErrForbidden
			}
			return nil
		},
		AuthorizeFields: func(ctx context.Context) (resource.FieldPolicy, error) {
			if owner(ctx) == "alice" {
				return resource.AllFields().Hide("budget"), nil
			}
			return resource.AllFields(), nil
		},
		AuthorizeRecordFields: func(_ context.Context, row article) (resource.FieldPolicy, error) {
			if row.Status == "active" {
				return resource.AllFields().Hide("note"), nil
			}
			return resource.AllFields(), nil
		},
		BeforeSave: func(ctx context.Context, op resource.Operation, row *article) error {
			if op == resource.Create {
				row.Owner, row.Status = owner(ctx), "draft"
			}
			return nil
		},
		ValidateUpdate: func(_ context.Context, row article) (validation.Errors, error) {
			var problems validation.Errors
			if row.Name == "Reserved" {
				problems.Add("name", "This name is reserved.")
			}
			return problems, nil
		},
		AfterWrite: func(_ context.Context, _ resource.Operation, row article) error {
			if row.Name == "Rollback" {
				return errors.New("private hook failure")
			}
			return nil
		},
	}
}

func authenticate(r *web.Request) (api.Identity, error) {
	var subject string
	switch r.Header.Get("Authorization") {
	case "Bearer alice":
		subject = "alice"
	case "Bearer bob":
		subject = "bob"
	case "Bearer offline":
		subject = "offline"
	default:
		return api.Identity{}, nil
	}
	return api.Identity{Principal: flint.Principal{Namespace: "users", Subject: subject}}, nil
}

func authorize(ctx context.Context, op api.Operation) error {
	if api.PublicationName(ctx) != "workspace" {
		return resource.ErrForbidden
	}
	if _, identified := api.Current(ctx); !identified && op == api.Create {
		return nil
	}
	switch owner(ctx) {
	case "alice":
		return nil
	case "bob":
		if op == api.List || op == api.Detail {
			return nil
		}
	case "offline":
		return errors.New("private access service failure")
	}
	return resource.ErrForbidden
}

func articleAPI() api.Config {
	return api.Config{
		Resources: []flint.Registration{flint.Model(articles())},
		Publications: []api.Publication{
			{
				Name: "catalog", Resource: "articles", Path: "/catalog",
				Guest: []api.Operation{api.List, api.Detail},
				List:  []string{"id", "name"}, Detail: []string{"name", "status"},
			},
			{
				Name: "workspace", Resource: "articles", Path: "/workspace",
				Guest: []api.Operation{api.Create}, Authenticate: authenticate, Authorize: authorize,
				List:   []string{"id", "name", "status", "note", "budget"},
				Detail: []string{"id", "name", "status", "note", "budget"},
				Create: []string{"name"}, Update: []string{"name", "note", "budget"}, Delete: true,
				PageSize: 10,
			},
		},
	}
}

func queryAPI() api.Config {
	cfg := articleAPI()
	// SQL filters and ordering require access to be independent of the row.
	res := articles()
	res.AuthorizeRecordFields = nil
	cfg.Resources[0] = flint.Model(res)
	cfg.Publications[1].Filters = []string{"status", resource.Search}
	cfg.Publications[1].Sorts = []string{"name"}
	return cfg
}

func newApp(t *testing.T, cfg api.Config) *laraveltest.Client {
	t.Helper()
	return newAppWithMiddleware(t, cfg, nil)
}

func newAppWithMiddleware(t *testing.T, cfg api.Config, outer web.Middleware) *laraveltest.Client {
	t.Helper()
	return newAppWithHooks(t, cfg, outer, nil)
}

type queryReads []string

func (q *queryReads) listen(_ context.Context, query db.ExecutedQuery) {
	if strings.HasPrefix(strings.ToLower(query.SQL), "select ") {
		*q = append(*q, query.SQL)
	}
}

func (q *queryReads) check(t *testing.T, label string, want int) {
	t.Helper()
	if len(*q) != want {
		t.Errorf("%s: got %d selects, want %d: %v", label, len(*q), want, *q)
	}
	for _, sql := range *q {
		if strings.Contains(strings.ToLower(sql), "count(") {
			t.Errorf("%s: unexpected count query: %s", label, sql)
		}
	}
	*q = nil
}

func newAppWithHooks(t *testing.T, cfg api.Config, outer web.Middleware, listener db.Listener) *laraveltest.Client {
	t.Helper()
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{
		QueryListener: listener,
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			if outer != nil {
				m.Global.Prepend(outer)
				api.ObserveResponses(m)
			}
		},
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{server},
		Routes: laravel.Routes{Web: func(router *routing.Router, _ *config.Config) {
			router.Get("/host", func(*web.Request) *web.Response { return web.HTML("Host page") })
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "memory"}))
	for _, sql := range []string{
		`CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)`,
		`INSERT INTO articles VALUES
			(1, 'Atlas', 'alice', 'active', 'sealed note', 'private budget', 1),
			(2, 'Sketch', 'alice', 'draft', 'review me', 'private budget', 1),
			(3, 'Beacon', 'bob', 'active', 'sealed note', 'public budget', 1),
			(4, 'Outline', 'alice', 'draft', 'first idea', 'private budget', 1)`,
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestStandalonePublications(t *testing.T) {
	t.Parallel()
	app := newApp(t, articleAPI())
	app.Get("/host").AssertOK().AssertSee("Host page")
	app.WithoutRedirects().Get("/admin").AssertNotFound()
	app.GetJSON("/api/articles").AssertNotFound()
	app.GetJSON("/api/catalog").AssertOK().AssertJSONCount("items", 2).AssertSee("Atlas").AssertSee("Beacon").
		AssertJSONMissingPath("items.0.status").AssertDontSee("budget").AssertDontSee("note")
	app.GetJSON("/api/catalog/1").AssertOK().AssertExactJSON(map[string]any{
		"data": map[string]string{"name": "Atlas", "status": "active"}, "revision": "1",
	})
	app.GetJSON("/api/catalog/2").AssertNotFound().AssertDontSee("Sketch")
	app.WithToken("alice").GetJSON("/api/catalog/2").AssertUnauthorized()

	alice := app.WithToken("alice")
	alice.GetJSON("/api/workspace").AssertOK().AssertJSONCount("items", 3).AssertSee("review me").
		AssertDontSee("budget").AssertDontSee("sealed note").AssertDontSee("Beacon")
	alice.GetJSON("/api/workspace/1").AssertOK().AssertJSONMissingPath("data.note").AssertDontSee("budget")
	alice.GetJSON("/api/workspace/1?fields=note").AssertBadRequest()
	alice.GetJSON("/api/workspace/2").AssertOK().AssertJSONPath("data.note", "review me").AssertDontSee("budget")
	alice.GetJSON("/api/workspace/3").AssertNotFound().AssertDontSee("Beacon")
	app.WithToken("bob").GetJSON("/api/workspace/3").AssertOK().AssertJSONPath("data.budget", "public budget")
	app.WithToken("bob").GetJSON("/api/workspace/2").AssertNotFound().AssertDontSee("Sketch")
}

func TestConflictingPublicationsFailAtStartup(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	cfg.Publications[1].Path = cfg.Publications[0].Path
	if _, err := api.New(cfg); err == nil {
		t.Fatal("accepted two publications at the same path")
	}
	cfg = articleAPI()
	cfg.Publications[1].Name = cfg.Publications[0].Name
	if _, err := api.New(cfg); err == nil {
		t.Fatal("accepted two publications with the same settings key")
	}
}

func TestQueryProjectionAndPagination(t *testing.T) {
	t.Parallel()
	app := newApp(t, queryAPI())
	alice := app.WithToken("alice")
	const query = "/api/workspace?fields=name&filter[status]=draft&sort=-name&pageSize=1&page="
	alice.GetJSON(query + "1").AssertOK().AssertExactJSON(map[string]any{
		"items": []map[string]string{{"name": "Sketch"}}, "page": 1, "pageSize": 1, "hasNext": true,
	})
	alice.GetJSON(query + "2").AssertOK().AssertExactJSON(map[string]any{
		"items": []map[string]string{{"name": "Outline"}}, "page": 2, "pageSize": 1, "hasNext": false,
	})
	alice.GetJSON("/api/workspace?search=ket&fields=name").AssertOK().AssertJSONCount("items", 1).
		AssertJSONPath("items.0.name", "Sketch")
	alice.GetJSON("/api/workspace?search=alice").AssertOK().AssertJSONCount("items", 0)
	alice.GetJSON("/api/workspace?search=Beacon").AssertOK().AssertJSONCount("items", 0)
	app.GetJSON("/api/catalog?search=Atlas").AssertBadRequest()
	for _, query := range []string{"fields=owner", "fields=budget", "sort=note", "filter[owner]=bob", "page=0", "pageSize=0"} {
		alice.GetJSON("/api/workspace?" + query).AssertBadRequest().AssertDontSee("private budget")
	}
	app.GetJSON("/api/catalog?fields=note").AssertBadRequest()
	app.GetJSON("/api/catalog?filter[status]=draft").AssertBadRequest()
}

func TestGuestCreateAndPublicationAdmission(t *testing.T) {
	t.Parallel()
	app := newApp(t, articleAPI())
	const path = "/api/workspace"
	app.GetJSON(path).AssertUnauthorized()
	app.GetJSON(path + "/1").AssertUnauthorized()
	body := map[string]any{"values": map[string]string{"name": "Suggestion"}}
	app.WithToken("invalid").PostJSON(path, body).AssertUnauthorized()
	app.WithToken("bob").PostJSON(path, body).AssertForbidden()
	app.WithToken("offline").PostJSON(path, body).AssertInternalServerError().AssertDontSee("private access service failure")
	app.PostJSON(path, map[string]any{"values": map[string]string{"name": ""}}).AssertUnprocessable()
	app.PostJSON(path, map[string]any{"values": map[string]string{"name": "Suggestion", "status": "active"}}).
		AssertUnprocessable()
	app.PostJSON(path, body).AssertCreated().AssertExactJSON(map[string]string{"id": "5", "revision": "1"})
	row, err := model.Query[article]().Find(app.Context(), 5)
	if err != nil || row.Name != "Suggestion" || row.Owner != "incoming" || row.Status != "draft" {
		t.Fatalf("unexpected submission: %+v, %v", row, err)
	}
	app.GetJSON(path + "/5").AssertUnauthorized()
	app.GetJSON("/api/catalog/5").AssertNotFound()
	app.WithToken("alice").GetJSON(path + "/5").AssertNotFound()
}

func TestGuestSubmissionWithoutReadRoutes(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	cfg.Publications = []api.Publication{{
		Name: "suggestions", Resource: "articles", Path: "/suggestions",
		Create: []string{"name"}, Guest: []api.Operation{api.Create},
	}}
	var live atomic.Pointer[api.Restrictions]
	live.Store(&api.Restrictions{})
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return live.Load(), nil
	}
	app := newApp(t, cfg)
	const path = "/api/suggestions"
	body := map[string]any{"values": map[string]string{"name": "Suggestion"}}
	app.GetJSON(path).AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	app.GetJSON(path + "/5").AssertNotFound()
	app.WithToken("invalid").PostJSON(path, body).AssertUnauthorized()
	live.Store(&api.Restrictions{Disabled: true})
	app.PostJSON(path, body).AssertForbidden()
	live.Store(&api.Restrictions{Guest: []api.Operation{}})
	app.PostJSON(path, body).AssertUnauthorized()
	live.Store(&api.Restrictions{})
	app.PostJSON(path, body).AssertCreated().AssertExactJSON(map[string]string{"id": "5", "revision": "1"})
	app.GetJSON(path + "/5").AssertNotFound()
}

func TestScopedWritesValidationAndRollback(t *testing.T) {
	t.Parallel()
	app := newApp(t, articleAPI())
	alice := app.WithToken("alice")
	const path = "/api/workspace/2"
	change := func(key, value string) map[string]any {
		return map[string]any{"values": map[string]string{key: value}, "revision": "1"}
	}
	app.PatchJSON(path, change("name", "Anonymous")).AssertUnauthorized()
	alice.PatchJSON("/api/workspace/3", change("name", "Other")).AssertNotFound()
	alice.WithHeader("If-Match", `"1"`).DeleteJSON("/api/workspace/1").AssertForbidden()
	alice.PatchJSON(path, change("status", "active")).AssertUnprocessable()
	alice.PatchJSON(path, change("budget", "Denied")).AssertUnprocessable()
	alice.PatchJSON("/api/workspace/1", change("note", "Denied")).AssertUnprocessable()
	alice.PatchJSON(path, change("name", "Reserved")).AssertUnprocessable()
	alice.PatchJSON(path, change("name", "Rollback")).AssertInternalServerError().AssertDontSee("private hook failure")
	row, err := model.Query[article]().Find(app.Context(), 2)
	if err != nil || row.Name != "Sketch" || row.Budget != "private budget" || row.Status != "draft" || row.Revision != 1 {
		t.Fatalf("failed mutation changed the article: %+v, %v", row, err)
	}
	alice.PatchJSON(path, change("name", "Revised")).AssertOK().AssertExactJSON(map[string]string{"id": "2", "revision": "2"})
	alice.PatchJSON(path, change("name", "Stale")).AssertConflict()
	alice.WithHeader("If-Match", `"1"`).DeleteJSON(path).AssertConflict()
	alice.GetJSON(path).AssertOK().AssertJSONPath("data.name", "Revised").AssertJSONPath("revision", "2")
	alice.WithHeader("If-Match", `"2"`).DeleteJSON(path).AssertNoContent()
	alice.GetJSON(path).AssertNotFound()
}

func TestLiveSettingsCanRevokeAndRestoreAccess(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	var live atomic.Pointer[api.Restrictions]
	live.Store(&api.Restrictions{})
	cfg.Settings = func(_ context.Context, name string) (*api.Restrictions, error) {
		if name == "workspace" {
			return live.Load(), nil
		}
		return &api.Restrictions{}, nil
	}
	app := newApp(t, cfg)
	alice := app.WithToken("alice")
	const path = "/api/workspace"
	alice.GetJSON(path).AssertOK().AssertJSONCount("items", 3)
	for _, limit := range []*api.Restrictions{
		{Disabled: true},
		{Operations: []api.Operation{}},
		{Fields: map[api.Operation][]string{api.List: {}}},
		{Fields: map[api.Operation][]string{api.List: {"owner"}}},
	} {
		live.Store(limit)
		alice.GetJSON(path).AssertForbidden().AssertDontSee("Sketch")
		app.GetJSON("/api/catalog").AssertOK()
	}
	live.Store(&api.Restrictions{Guest: []api.Operation{}})
	app.PostJSON(path, map[string]any{"values": map[string]string{"name": "No guest"}}).AssertUnauthorized()
	live.Store(&api.Restrictions{Fields: map[api.Operation][]string{api.Update: {}}})
	alice.PatchJSON(path+"/2", map[string]any{"values": map[string]string{"name": "Denied"}, "revision": "1"}).
		AssertForbidden()
	live.Store(&api.Restrictions{})
	alice.GetJSON(path+"/2").AssertOK().AssertJSONPath("data.name", "Sketch").AssertJSONPath("revision", "1")
	alice.GetJSON(path).AssertOK().AssertJSONCount("items", 3)
}

func TestCredentialAndPublicationLimitsIntersect(t *testing.T) {
	t.Parallel()
	cfg := queryAPI()
	cfg.Settings = func(_ context.Context, name string) (*api.Restrictions, error) {
		if name != "workspace" {
			return nil, errors.New("private settings service failure")
		}
		return &api.Restrictions{
			Fields:   map[api.Operation][]string{api.List: {"name", "status", "owner"}, api.Detail: {"id"}},
			PageSize: 2,
		}, nil
	}
	cfg.Publications[1].Authenticate = func(r *web.Request) (api.Identity, error) {
		if r.Header.Get("Authorization") != "Bearer limited" {
			return authenticate(r)
		}
		return api.Identity{
			Principal: flint.Principal{Namespace: "users", Subject: "alice"},
			Restrictions: &api.Restrictions{
				Operations: []api.Operation{api.List, api.Detail, api.Update},
				Fields: map[api.Operation][]string{
					api.List: {"name", "note", "owner"}, api.Detail: {"note"}, api.Update: {"name"},
				},
				PageSize: 1,
			},
		}, nil
	}
	app := newApp(t, cfg)
	app.GetJSON("/api/catalog").AssertInternalServerError().AssertDontSee("private settings service failure")
	const path = "/api/workspace"
	limited := app.WithToken("limited")
	limited.GetJSON(path + "?sort=name").AssertOK().AssertExactJSON(map[string]any{
		"items": []map[string]string{{"name": "Atlas"}}, "page": 1, "pageSize": 1, "hasNext": true,
	})
	limited.GetJSON(path + "?fields=owner").AssertBadRequest()
	limited.GetJSON(path + "?filter[status]=draft").AssertBadRequest()
	limited.GetJSON(path + "?pageSize=2").AssertBadRequest()
	limited.GetJSON(path + "/2").AssertForbidden()
	limited.WithHeader("If-Match", `"1"`).DeleteJSON(path + "/2").AssertForbidden()
	limited.PatchJSON(path+"/2", map[string]any{"values": map[string]string{"note": "Denied"}, "revision": "1"}).
		AssertUnprocessable()
	app.WithToken("alice").GetJSON(path+"?sort=name").AssertOK().AssertJSONPath("pageSize", 2).
		AssertJSONPath("items.0.status", "active").AssertJSONMissingPath("items.0.owner")
	app.WithToken("alice").GetJSON(path + "/2").AssertOK().AssertExactJSON(map[string]any{
		"data": map[string]string{"id": "2"}, "revision": "1",
	})
}

func TestDecisionCannotBypassAdmissionOrBroadenSettings(t *testing.T) {
	t.Parallel()
	cfg := articleAPI()
	cfg.Publications[0].Decide = func(ctx context.Context, op api.Operation, caller api.Identity) ([]*api.Restrictions, error) {
		if api.PublicationName(ctx) != "catalog" || caller.Principal.Valid() {
			t.Error("unexpected audience or guest")
		}
		if op == api.Detail {
			return []*api.Restrictions{{Guest: []api.Operation{}}}, nil
		}
		return []*api.Restrictions{{Fields: map[api.Operation][]string{api.List: {"name", "status"}}}}, nil
	}
	cfg.Publications[1].Decide = func(_ context.Context, op api.Operation, caller api.Identity) ([]*api.Restrictions, error) {
		if !caller.Principal.Valid() || op == api.List {
			return nil, nil
		}
		return []*api.Restrictions{{}, nil}, nil
	}
	app := newApp(t, cfg)
	app.GetJSON("/api/catalog").AssertOK().AssertJSONPath("items.0.name", "Atlas").
		AssertJSONMissingPath("items.0.id").AssertJSONMissingPath("items.0.status")
	app.GetJSON("/api/catalog/1").AssertForbidden()
	app.WithToken("alice").GetJSON("/api/workspace").AssertForbidden()
	app.WithToken("alice").GetJSON("/api/workspace/1").AssertForbidden()
}

func TestStaticPublicationWinsOverDetail(t *testing.T) {
	for _, order := range []string{"static-first", "detail-first"} {
		t.Run(order, func(t *testing.T) {
			cfg := articleAPI()
			cfg.Publications[1].Path = "/catalog/featured"
			if order == "static-first" {
				slices.Reverse(cfg.Publications)
			}
			app := newApp(t, cfg)
			app.GetJSON("/api/catalog/featured").AssertUnauthorized()
			app.WithToken("alice").GetJSON("/api/catalog/featured").AssertOK().AssertJSONCount("items", 3)
			app.GetJSON("/api/catalog/1").AssertOK().AssertJSONPath("data.name", "Atlas")
		})
	}
}

func TestPublicationFailureStatus(t *testing.T) {
	cfg := articleAPI()
	var failure error
	cfg.Publications[0].Authorize = func(context.Context, api.Operation) error { return failure }
	cfg.Publications[0].Respond = func(context.Context, api.Operation, int, any) *web.Response { return nil }
	app := newApp(t, cfg)
	for _, tc := range []struct {
		err    error
		status int
	}{
		{access.ErrDenied, http.StatusForbidden},
		{access.ErrUnavailable, http.StatusServiceUnavailable},
		{api.ErrUnauthenticated, http.StatusUnauthorized},
		{resource.ErrNotFound, http.StatusNotFound},
		{&resource.ConflictError{}, http.StatusConflict},
		{&resource.ValidationError{}, http.StatusUnprocessableEntity},
		{errors.New("unexpected"), http.StatusInternalServerError},
		{nil, http.StatusInternalServerError}, // Successful operation with a nil formatter result.
	} {
		failure = tc.err
		if failure != nil {
			failure = fmt.Errorf("private detail: %w", failure)
		}
		app.GetJSON("/api/catalog").AssertStatus(tc.status).AssertJSONPath("error", http.StatusText(tc.status)).
			AssertHeader("Cache-Control", "private, no-store").AssertDontSee("private detail")
	}
}

func TestWritePreconditionsBeforeLookup(t *testing.T) {
	t.Parallel()
	alice := newApp(t, articleAPI()).WithToken("alice")
	const path = "/api/workspace/9999"
	change := map[string]any{"values": map[string]string{"name": "Example"}}
	alice.PatchJSON(path, change).AssertBadRequest()
	alice.DeleteJSON(path).AssertBadRequest()
	alice.WithHeader("If-Match", `"1"`).PatchJSON(path, change).AssertNotFound()
	alice.WithHeader("If-Match", `"1"`).DeleteJSON(path).AssertNotFound()
}
