//go:build !flintfast

package settings_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type article struct {
	ID   int64  `db:"id,pk"`
	Name string `db:"name"`
	Note string `db:"note"`
}

func (article) TableName() string { return "articles" }

func apiApp(t *testing.T, dsn string, cfg settings.Config) (*laraveltest.Client, *settings.Manager) {
	t.Helper()
	m := manager(t, cfg)
	articles := flint.Model(flint.Resource[article]{
		Key: "articles", Title: "Articles", ReadOnly: true,
		Pagination: datagrid.Pagination{DefaultSize: 5},
		Scope:      flint.AllRows[article], Authorize: func(context.Context, resource.Operation, *article) error { return nil },
		Fields: []flint.Field{
			fields.Integer("id", "ID"), fields.Text("name", "Name", fields.Filterable(), fields.Sortable()), fields.Text("note", "Note"),
		},
	})
	server, err := api.New(api.Config{
		Resources: []flint.Registration{articles}, Publications: cfg.Publications, Settings: m.Settings, Grant: m.Grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server}},
		laraveltest.Env(map[string]string{"DATABASE_URL": dsn}))
	return app, m
}

func seedAPI(t *testing.T, ctx context.Context, m *settings.Manager) {
	t.Helper()
	if err := m.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, note TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO articles VALUES (1, 'Atlas', 'Internal')"); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationDefaultCeilingMatchesStoredGrant(t *testing.T) {
	cfg := declarations()
	cfg.Publications[0].PageSize = 0
	app, m := apiApp(t, "sqlite::memory:", cfg)
	ctx := flint.WithPrincipal(app.Context(), flint.Principal{Namespace: "staff", Subject: "owner"})
	seedAPI(t, ctx, m)
	id := api.Identity{Principal: flint.Principal{Namespace: "clients", Subject: "2"}, CredentialID: "read"}
	if err := m.Enroll(ctx, "catalog", id); err != nil {
		t.Fatal(err)
	}
	grant, err := m.Grant(ctx, "catalog", id)
	if err != nil || grant.PageSize != datagrid.DefaultPageSize {
		t.Fatalf("stored ceiling: %+v, %v", grant, err)
	}
	app.GetJSON("/api/catalog").AssertOK().AssertJSONPath("pageSize", grant.PageSize)
	app.GetJSON("/api/catalog?pageSize=10").AssertOK()
	app.GetJSON("/api/catalog?pageSize=26").AssertBadRequest()
}

func TestRunningAPISeesPanelChanges(t *testing.T) {
	const childEnv = "FLINT_SETTINGS_PANEL_TEST_DB"
	if dsn := os.Getenv(childEnv); dsn != "" {
		editInPanel(t, dsn, os.Getenv("FLINT_SETTINGS_NEW_DECLARATION") == "1")
		return
	}
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "settings.sqlite")
	app, m := apiApp(t, dsn, declarations())
	ctx := app.Context()
	seedAPI(t, ctx, m)
	app.GetJSON("/api/catalog").AssertOK().AssertJSONPath("items.0.name", "Atlas")
	app.GetJSON("/api/other").AssertOK().AssertJSONPath("items.0.note", "Internal")
	app.GetJSON("/admin/api-publications").AssertNotFound()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runPanel := func(version string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestRunningAPISeesPanelChanges$")
		cmd.Env = append(os.Environ(), childEnv+"="+dsn, "FLINT_SETTINGS_NEW_DECLARATION="+version)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("panel process: %v\n%s", err, output)
		}
	}
	runPanel("0")
	app.GetJSON("/api/catalog").AssertForbidden().AssertDontSee("Atlas")
	app.GetJSON("/api/other").AssertOK().AssertJSONPath("items.0.note", "Internal")
	actor := flint.WithPrincipal(ctx, flint.Principal{Namespace: "staff", Subject: "owner"})
	_, err = m.Update(actor, "catalog", resource.UpdateCommand{Revision: "2", Values: map[string]any{
		settings.Disabled: false, settings.List: []string{"id"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	app.GetJSON("/api/catalog").AssertOK().AssertJSONPath("items.0.id", "1").AssertJSONMissingPath("items.0.name")
	app.GetJSON("/api/catalog?sort=name").AssertBadRequest()

	// A rolling upgrade can deploy the new panel before the older API exits.
	// Its only selected field is unknown to the old API. Never fall back to all.
	runPanel("1")
	app.GetJSON("/api/catalog").AssertForbidden().AssertDontSee("Internal").AssertDontSee("Atlas")
	app.GetJSON("/api/other").AssertOK()
	updated, _ := apiApp(t, dsn, newDeclarations())
	updated.GetJSON("/api/catalog").AssertOK().AssertJSONPath("items.0.note", "Internal").AssertJSONMissingPath("items.0.name")
}

func newDeclarations() settings.Config {
	cfg := declarations()
	cfg.Publications[0].List = []string{"name", "note"}
	return cfg
}

func settingsPanel(t *testing.T, dsn string, m *settings.Manager, extra ...flint.Module) *laraveltest.Client {
	t.Helper()
	manifest := `{"client":"react","contract":9,"pages":["Flint/Root","Flint/Error","Flint/Resources/Index",
		"Flint/Resources/Form","Flint/Settings/Index","Flint/Settings/ServiceKeys"]}`
	panel := flint.New(flint.Config{
		TablePrefix: "office_",
		ClientFS: fstest.MapFS{
			"flint-manifest.json": {Data: []byte(manifest)},
			"app.js":              {Data: []byte("export {}\n")},
			"style.css":           {Data: []byte("/* test */\n")},
		},
		ResolvePrincipal: func(r *web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "staff", Subject: r.Header.Get("X-Test-Staff")}, true, nil
		},
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, append([]flint.Module{flint.CRUD(m.Resource())}, extra...)...)
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{panel}},
		laraveltest.Env(map[string]string{"DATABASE_URL": dsn, "SESSION_DRIVER": "memory"}))
	app.Command("migrate --force").AssertSuccessful()
	return app
}

func TestSettingsEditRequiresListAndUpdate(t *testing.T) {
	for _, allowed := range []resource.Operation{resource.List, resource.Update} {
		t.Run(string(allowed), func(t *testing.T) {
			cfg := declarations()
			cfg.Authorize = func(_ context.Context, op resource.Operation) error {
				if op == allowed {
					return nil
				}
				return resource.ErrForbidden
			}
			dsn := "sqlite://" + filepath.Join(t.TempDir(), "split.sqlite")
			server, m := apiApp(t, dsn, cfg)
			ctx := server.Context()
			seedAPI(t, ctx, m)
			panel := settingsPanel(t, dsn, m).WithHeader("X-Test-Staff", "editor")
			const path = "/admin/api-publications/catalog"
			cmd := resource.UpdateCommand{Revision: "1", Values: map[string]any{settings.Disabled: true}}
			panel.Get(path + "/edit").AssertForbidden()
			panel.PatchJSON(path, map[string]any{"revision": cmd.Revision, "values": cmd.Values}).AssertForbidden()
			if _, err := m.ReadForUpdate(ctx, "catalog"); !errors.Is(err, resource.ErrForbidden) {
				t.Fatalf("Go form with only %s: %v", allowed, err)
			}
			if _, err := m.Update(ctx, "catalog", cmd); !errors.Is(err, resource.ErrForbidden) {
				t.Fatalf("Go update with only %s: %v", allowed, err)
			}
			server.GetJSON("/api/catalog").AssertOK()
		})
	}
}

func editInPanel(t *testing.T, dsn string, updated bool) {
	t.Helper()
	cfg := declarations()
	if updated {
		cfg = newDeclarations()
	}
	app := settingsPanel(t, dsn, manager(t, cfg))
	const path = "/admin/api-publications/catalog"
	disable := map[string]any{"revision": "1", "values": map[string]any{settings.Disabled: true}}
	app.WithHeader("X-Test-Staff", "viewer").PatchJSON(path, disable).AssertForbidden()
	owner := app.WithHeader("X-Test-Staff", "owner")
	owner.Get(path + "/edit").AssertOK().AssertInertia("Flint/Resources/Form")
	if updated {
		owner.PatchJSON(path, map[string]any{"revision": "3", "values": map[string]any{settings.List: []string{"note"}}}).AssertOK()
		return
	}
	owner.PatchJSON(path, map[string]any{"revision": "1", "values": map[string]any{settings.List: []string{"note"}}}).
		AssertUnprocessable()
	owner.PatchJSON(path, disable).AssertOK()
	owner.PatchJSON(path, disable).AssertConflict()
}

func TestPanelEndpointChangesCannotExpandAnIssuedGrant(t *testing.T) {
	cfg := declarations()
	p := &cfg.Publications[0]
	owner := flint.Principal{Namespace: "clients", Subject: "17"}
	p.Authenticate = api.Bearer(func(context.Context, string) (flint.Principal, []string, error) { return owner, nil, nil })
	p.Authorize = func(context.Context, api.Operation) error { return nil }
	project := func(_ context.Context, row api.Record) (map[string]any, error) { return row.Values, nil }
	p.Endpoints = []api.Endpoint{
		{Kind: api.CustomRead, Key: "price", Fields: []string{"name", "note"}, Handle: project},
		{Kind: api.CustomRead, Key: "stock", Fields: []string{"note"}, Handle: project},
	}
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "endpoints.sqlite")
	app, m := apiApp(t, dsn, cfg)
	ctx := flint.WithPrincipal(app.Context(), flint.Principal{Namespace: "staff", Subject: "owner"})
	seedAPI(t, ctx, m)
	panel := settingsPanel(t, dsn, m)
	const (
		path      = "/admin/api-publications/catalog"
		pricePath = "/api/catalog/1/-/custom-read.price"
		stockPath = "/api/catalog/1/-/custom-read.stock"
	)
	edit := map[string]any{"revision": "1", "values": map[string]any{settings.Operations: []string{"custom-read.price:name"}}}
	panel.WithHeader("X-Test-Staff", "viewer").PatchJSON(path, edit).AssertForbidden()
	editor := panel.WithHeader("X-Test-Staff", "owner")
	editor.Get(path + "/edit").AssertOK().AssertSee("custom-read.price:note")
	editor.PatchJSON(path, edit).AssertOK()
	enroll := func(token string) *laraveltest.Client {
		t.Helper()
		if err := m.Enroll(ctx, "catalog", api.Identity{Principal: owner, CredentialID: api.BearerID(token)}); err != nil {
			t.Fatal(err)
		}
		return app.WithToken(token)
	}
	old := enroll("before")
	old.GetJSON(pricePath).AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONMissingPath("data.note")
	old.GetJSON(stockPath).AssertForbidden()
	editor.PatchJSON(path, map[string]any{"revision": "2", "values": map[string]any{
		settings.Operations: []string{"custom-read.price:name", "custom-read.price:note", "custom-read.stock:note"},
	}}).AssertOK()
	old.GetJSON(pricePath).AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONMissingPath("data.note")
	old.GetJSON(stockPath).AssertForbidden()
	fresh := enroll("after")
	fresh.GetJSON(pricePath).AssertOK().AssertJSONPath("data.note", "Internal")
	fresh.GetJSON(stockPath).AssertOK().AssertJSONPath("data.note", "Internal").AssertJSONMissingPath("data.name")
	restarted, _ := apiApp(t, dsn, cfg)
	restarted.WithToken("before").GetJSON(pricePath).AssertOK().AssertJSONPath("data.name", "Atlas").
		AssertJSONMissingPath("data.note")
	restarted.WithToken("before").GetJSON(stockPath).AssertForbidden()
	restarted.WithToken("after").GetJSON(stockPath).AssertOK().AssertJSONPath("data.note", "Internal")
}

func TestCredentialGrantSurvivesRestartWithoutExpansion(t *testing.T) {
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "grants.sqlite")
	cfg := declarations()
	principal := flint.Principal{Namespace: "clients", Subject: "17"}
	old := api.Identity{Principal: principal, CredentialID: api.BearerID("old-key")}
	cfg.Publications[0].Authenticate = api.Bearer(func(_ context.Context, token string) (flint.Principal, []string, error) {
		if token != "old-key" && token != "new-key" {
			return flint.Principal{}, nil, api.ErrUnauthenticated
		}
		return principal, []string{"read"}, nil
	})
	cfg.Publications[0].Authorize = func(context.Context, api.Operation) error { return nil }
	const path = "/api/catalog"
	actor := flint.Principal{Namespace: "staff", Subject: "owner"}
	t.Run("issue", func(t *testing.T) {
		app, m := apiApp(t, dsn, cfg)
		ctx := flint.WithPrincipal(app.Context(), actor)
		seedAPI(t, ctx, m)
		before := app.WithToken("old-key")
		before.GetJSON(path).AssertForbidden()
		app.GetJSON(path).AssertOK()
		_, err := m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "1", Values: map[string]any{
			settings.List: []string{"name"}, settings.Operations: []string{"list"},
			settings.Filters: []string{}, settings.Sorts: []string{}, settings.PageSize: 1,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Enroll(ctx, "catalog", old); err != nil {
			t.Fatal(err)
		}
		before.GetJSON(path).AssertOK().AssertJSONPath("pageSize", 1).AssertJSONMissingPath("items.0.id")
		_, err = m.Update(ctx, "catalog", resource.UpdateCommand{Revision: "2", Values: map[string]any{
			settings.List: []string{"id", "name"}, settings.Operations: []string{"list", "detail"},
			settings.Filters: []string{"name"}, settings.Sorts: []string{"name"}, settings.PageSize: 10,
		}})
		if err != nil {
			t.Fatal(err)
		}
	})
	app, m := apiApp(t, dsn, cfg)
	ctx := flint.WithPrincipal(app.Context(), actor)
	if err := m.Enroll(ctx, "catalog", old); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("second enrollment: %v", err)
	}
	before := app.WithToken("old-key")
	before.GetJSON(path).AssertOK().AssertJSONPath("items.0.name", "Atlas").AssertJSONMissingPath("items.0.id").
		AssertJSONPath("pageSize", 1)
	before.GetJSON(path + "/1").AssertForbidden()
	for _, query := range []string{"?filter[name]=Atlas", "?sort=name", "?pageSize=2", "?fields=id"} {
		before.GetJSON(path + query).AssertBadRequest()
	}
	next := api.Identity{Principal: principal, CredentialID: api.BearerID("new-key")}
	if err := m.Enroll(ctx, "catalog", next); err != nil {
		t.Fatal(err)
	}
	after := app.WithToken("new-key")
	after.GetJSON(path+"?sort=name&filter[name]=Atlas&pageSize=2").AssertOK().AssertJSONPath("items.0.id", "1")
	after.GetJSON(path + "/1").AssertOK()
	if err := m.RevokeGrant(ctx, "catalog", old); err != nil {
		t.Fatal(err)
	}
	before.GetJSON(path).AssertForbidden()
	if err := m.Enroll(ctx, "catalog", old); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("reenrolled revoked key: %v", err)
	}
	before.GetJSON(path).AssertForbidden()
	after.GetJSON(path).AssertOK()
}
