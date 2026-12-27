package main_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
)

func TestStarterLaravelTokensSurviveManagementUpgrade(t *testing.T) {
	// Keep the same SQLite file, application key and Laravel API on every boot.
	// Each subtest closes its application before the next one migrates the file.
	env := databaseEnv(t, "memory").With(map[string]string{
		"BCRYPT_ROUNDS": "4", "FLINT_INDEPENDENT_AUTH": "true", "FLINT_DEMO_API_TOKENS": "true",
	})
	boot := func(t *testing.T, management bool) *laraveltest.Client {
		t.Helper()
		options, panel := bootstrap.BuildWithModules(env, func(modules []flint.Module) []flint.Module {
			if management {
				return modules
			}
			return slices.DeleteFunc(modules, func(m flint.Module) bool {
				return m.ID == "flint.api-tokens" || m.ID == "flint.api-tokens.admin"
			})
		})
		app := laraveltest.New(t, options)
		app.Command("migrate --force").AssertSuccessful()
		if err := panel.Access().Start(app.Context()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(panel.Access().Stop)
		ready, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if err := panel.Access().WaitReady(ready); err != nil {
			t.Fatal(err)
		}
		// Only registered settings pages are accepted as login return destinations.
		for _, path := range []string{
			"/admin/settings/api-tokens", "/admin/settings/user-api-tokens", "/admin/settings/admin-api-tokens",
		} {
			login := adminLoginPath
			if management {
				login += "?return_to=" + url.QueryEscape(path)
			}
			app.WithoutRedirects().Get(path).AssertRedirect(login)
		}
		return app
	}

	var legacy, managed, standalone string
	t.Run("before installation", func(t *testing.T) {
		app := boot(t, false)
		assertTable(t, app, "flint_admin_tokens", false)
		app.Command("db:seed demo --force").AssertSuccessful()
		legacy = issueStarterHostToken(t, app, "Legacy client")
		app.WithToken(legacy).Get(sellersAPI).AssertNotFound()
	})
	t.Run("install management", func(t *testing.T) {
		app := boot(t, true)
		assertTable(t, app, "flint_admin_tokens", true)
		assertStarterHostToken(t, app, legacy, "Legacy client")
		managed = issueStarterHostToken(t, app, "Managed client")
		app.WithToken(legacy).Get(sellersAPI).AssertUnauthorized()
	})
	t.Run("remove management", func(t *testing.T) {
		app := boot(t, false)
		assertTable(t, app, "flint_admin_tokens", true)
		assertStarterHostToken(t, app, legacy, "Legacy client")
		assertStarterHostToken(t, app, managed, "Managed client")
		app.WithToken(legacy).Get(sellersAPI).AssertNotFound()
		app.WithToken(legacy).Delete("/api/tokens/current").AssertNoContent()
		app.WithToken(legacy).Get("/api/me").AssertStatus(http.StatusUnauthorized)
		standalone = issueStarterHostToken(t, app, "Standalone client")
	})
	t.Run("reinstall management", func(t *testing.T) {
		app := boot(t, true)
		app.WithToken(legacy).Get("/api/me").AssertStatus(http.StatusUnauthorized)
		assertStarterHostToken(t, app, managed, "Managed client")
		assertStarterHostToken(t, app, standalone, "Standalone client")
		app.WithToken(standalone).Delete("/api/tokens/current").AssertNoContent()
		app.WithToken(standalone).Get("/api/me").AssertStatus(http.StatusUnauthorized)
		assertStarterHostToken(t, app, managed, "Managed client")
	})
}

func issueStarterHostToken(t *testing.T, app *laraveltest.Client, name string) string {
	t.Helper()
	issued := app.PostJSON("/api/tokens", map[string]any{
		"email": seeders.DemoEmail, "password": seeders.DemoPassword, "name": name, "scopes": []string{"profile:read"},
	}).AssertStatus(http.StatusCreated).JSON[struct {
		Token string `json:"token"`
	}]()
	assertStarterHostToken(t, app, issued.Token, name)
	return issued.Token
}

func assertStarterHostToken(t *testing.T, app *laraveltest.Client, token, name string) {
	t.Helper()
	app.WithToken(token).Get("/api/me").AssertOK().
		AssertJSONPath("user.email", seeders.DemoEmail).
		AssertJSONPath("token.name", name)
}
