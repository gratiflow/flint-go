//go:build !flintfast && flintbrowser

package settings_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/hash"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/resource"
)

const fixturePassword = "publication-form-fixture"

func TestPublicationSettingsBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("full browser suite")
	}
	if os.Getenv("FLINT_PLAYWRIGHT_PACKAGE") == "" {
		t.Fatal("set FLINT_PLAYWRIGHT_PACKAGE to the installed Playwright index.mjs")
	}
	for _, client := range []flint.Client{flint.React, flint.Vue} {
		for _, login := range []string{"laravel", "independent"} {
			for _, locale := range []string{"en", "ru"} {
				t.Run(string(client)+"/"+login+"/"+locale, func(t *testing.T) {
					checkPublicationForm(t, client, login, locale)
				})
			}
		}
	}
}

func checkPublicationForm(t *testing.T, client flint.Client, login, locale string) {
	t.Helper()
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "catalog.sqlite")
	cfg := declarations()
	cfg.Authorize = func(ctx context.Context, op resource.Operation) error {
		actor, ok := flint.PrincipalFrom(ctx)
		if ok && (actor.Namespace == "laravel" || actor.Namespace == "flint-admin") {
			return flint.From(ctx).Access().Check(ctx, flint.ResourcePermission("api-publications", op))
		}
		return resource.ErrForbidden
	}
	// The API and panel share a database but have separate Laravel applications.
	api, m := apiApp(t, dsn, cfg)
	seedAPI(t, api.Context(), m)
	api.GetJSON("/api/catalog").AssertOK().AssertJSONPath("pageSize", 10)
	host := httptest.NewUnstartedServer(nil)
	defer host.Close()
	origin := "http://" + host.Listener.Addr().String()
	app, panel := publicationHost(t, dsn, client, login, locale, m, origin)
	host.Config.Handler = app
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	err := panel.RunServerRuntime(app.Context(ctx), func(running context.Context) error {
		if err := panel.Access().WaitReady(running); err != nil {
			return err
		}
		host.Start()
		cmd := exec.CommandContext(running, "node", "testdata/publications.mjs")
		cmd.Env = append(os.Environ(), "FLINT_FORM_FIXTURE_PASSWORD="+fixturePassword,
			"FLINT_FORM_ORIGIN="+host.URL, "FLINT_FORM_LOGIN="+login, "FLINT_FORM_LOCALE="+locale)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Logf("publication form: %s", output)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	api.GetJSON("/api/catalog").AssertOK().AssertJSONPath("pageSize", 2).AssertJSONPath("items.0.name", "Atlas")
	api.GetJSON("/api/catalog?pageSize=3").AssertBadRequest()
	api.GetJSON("/api/other").AssertOK().AssertJSONPath("items.0.note", "Internal")
}

func publicationHost(
	t *testing.T, dsn string, client flint.Client, login, locale string, m *settings.Manager, origin string,
) (*laravel.App, *flint.Panel) {
	t.Helper()

	keys, migration := serviceModule(t)
	modules := []flint.Module{flint.CRUD(m.Resource()), flint.Locale(flint.LocaleOptions{Default: locale}), flint.Settings(), keys}
	rbac := access.Config{Headless: true}
	opts := laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_URL": origin, "APP_BASE_PATH": t.TempDir(),
			"APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "DATABASE_URL": dsn, "SESSION_DRIVER": "memory", "BCRYPT_ROUNDS": "4",
		}),
		Drivers: []db.Driver{sqlite.Driver}, Migrations: []db.Migration{migration},
	}
	if login == "independent" {
		modules = append(modules, adminauth.Module())
	} else {
		rbac.Source = publicationRoles{}
		opts.Middleware = func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[publicationUser]{}) }
		opts.Routes.Web = publicationLogin
	}
	panel := flint.New(flint.Config{
		Client: client, ClientFS: os.DirFS(filepath.Join("..", "..", "ui", "dist", string(client))), TablePrefix: "office_",
	}, append(modules, access.Module(rbac))...)
	opts.Packages = []laravel.Package{panel}
	panel.InstallOptions(&opts)
	app, err := laravel.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := app.Call(t.Context(), console.New(nil, t.Output(), t.Output()), "migrate", "--force"); err != nil {
		t.Fatal(err)
	}
	ctx := app.Context(t.Context())
	if login == "independent" {
		answers := strings.NewReader(fixturePassword + "\n" + fixturePassword + "\n")
		cli := console.New(answers, t.Output(), t.Output())
		if err := app.Call(t.Context(), cli, "flint:admin:create", "editor@example.test"); err != nil {
			t.Fatal(err)
		}
	} else {
		seedPublicationUsers(t, ctx)
	}
	return app, panel
}

type publicationRoles struct{}

func (publicationRoles) Load(context.Context) (access.Snapshot, error) {
	editor := flint.Principal{Namespace: "laravel", Subject: "1"}
	reader := flint.Principal{Namespace: "laravel", Subject: "2"}
	list := flint.ResourcePermission("api-publications", resource.List)
	edit := flint.ResourcePermission("api-publications", resource.Update)
	return access.Snapshot{
		Generation: 1, Members: []flint.Principal{editor, reader},
		Roles: []access.Role{
			{ID: "editors", Name: "Editors", Permissions: []string{list, edit}},
			{ID: "readers", Name: "Readers", Permissions: []string{list}},
		},
		Assignments: []access.Assignment{
			{Principal: editor, RoleID: "editors"},
			{Principal: reader, RoleID: "readers"},
		},
	}, nil
}

type publicationUser struct {
	ID            string
	Email         string
	Password      string
	RememberToken *string
}

func (publicationUser) TableName() string         { return "publication_users" }
func (u publicationUser) AuthIdentifier() string  { return u.ID }
func (u publicationUser) AuthPassword() string    { return u.Password }
func (publicationUser) AuthRememberToken() string { return "" }

func seedPublicationUsers(t *testing.T, ctx context.Context) {
	t.Helper()
	_, err := db.Exec(ctx, "CREATE TABLE publication_users (id TEXT PRIMARY KEY, email TEXT, password TEXT, remember_token TEXT)")
	if err != nil {
		t.Fatal(err)
	}
	password, err := hash.From(ctx).Make(fixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO publication_users (id,email,password)
        VALUES ('1','editor@example.test',?),('2','reader@example.test',?)`, password, password)
	if err != nil {
		t.Fatal(err)
	}
}

func publicationLogin(router *routing.Router, _ *config.Config) {
	router.Get("/login", func(r *web.Request) *web.Response { return web.JSON(r.Session().Token()) })
	router.Post("/login", func(r *web.Request) *web.Response {
		var login struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := r.BindInto(&login); err != nil {
			return web.Fail(err)
		}
		if err := auth.Attempt(r, login.Email, login.Password, false); err != nil {
			return web.Fail(err)
		}
		return web.NoContent()
	})
}
