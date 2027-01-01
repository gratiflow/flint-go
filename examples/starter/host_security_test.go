package main_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
	"github.com/gratiflow/flint-go/examples/starter/models"
)

const (
	hostSecurityURL = "/admin/settings/security"
	hostTokensURL   = "/admin/settings/api-tokens"
)

func hostSecurityApp(t *testing.T, settings map[string]string, listeners ...laravel.Listener) *laraveltest.Client {
	t.Helper()
	env := databaseEnv(t, "cookie").With(map[string]string{"BCRYPT_ROUNDS": "4"}).With(settings)
	options := bootstrap.Options(env)
	options.Listeners = append(options.Listeners, listeners...)
	app := laraveltest.New(t, options)
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()
	return app
}

func hostBrowser(t *testing.T, app *laraveltest.Client, email, password string) *laraveltest.Client {
	t.Helper()
	client := app.NewBrowser().WithoutRedirects()
	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {email}, "password": {password},
	}).AssertRedirect("/")
	return client
}

func TestStarterHostSecuritySessions(t *testing.T) {
	t.Parallel()
	var signedOut, changed atomic.Int32
	app := hostSecurityApp(t, map[string]string{"FLINT_HOST_2FA": "false"},
		laravel.Listen(func(context.Context, auth.OtherDevicesLoggedOut[models.User]) error {
			signedOut.Add(1)
			return nil
		}),
		laravel.Listen(func(context.Context, auth.PasswordUpdated[models.User]) error {
			changed.Add(1)
			return nil
		}))
	first := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	other := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	unrelated := hostBrowser(t, app, "editor@example.test", seeders.DemoPassword)
	token := issueStarterHostToken(t, app, "Reader")
	page := first.Get(hostSecurityURL).AssertOK().AssertInertia("Flint/Settings/Security").
		AssertProp("accountSecurity.action", hostSecurityURL).AssertPropCount("accountSecurity.sections", 2)
	originalID := page.Request.Session().ID()
	if originalID == other.Get(hostSecurityURL).AssertOK().Request.Session().ID() {
		t.Fatal("expected separate sessions")
	}
	csrf := page.Request.Session().Token()
	signOut := func(password string) *webtest.Response {
		return first.Post(hostSecurityURL, url.Values{
			"_token": {csrf}, "action": {"logout_other_devices"}, "current_password": {password},
		})
	}
	signOut("incorrect").AssertStatus(http.StatusUnprocessableEntity).
		AssertProp("accountSecurity.message", "The current password is incorrect.")
	if signedOut.Load() != 0 {
		t.Fatal("incorrect password signed out another device")
	}
	other.Get(hostSecurityURL).AssertOK()
	assertStarterHostToken(t, app, token, "Reader")
	signOut(seeders.DemoPassword).AssertStatus(http.StatusSeeOther).AssertRedirect(hostSecurityURL)
	refreshed := first.Get(hostSecurityURL).AssertOK().
		AssertProp("accountSecurity.message", "Signed out on other devices. Your API tokens are still valid.")
	currentID := refreshed.Request.Session().ID()
	if currentID == originalID || refreshed.Request.Session().Token() == csrf ||
		first.Get(hostSecurityURL).AssertOK().AssertPropMissing("accountSecurity.message").Request.Session().ID() != currentID {
		t.Fatal("the refreshed session must remain valid on the following request")
	}
	other.Get(hostSecurityURL).AssertRedirect("/login")
	unrelated.Get(hostSecurityURL).AssertOK()
	assertStarterHostToken(t, app, token, "Reader")
	if signedOut.Load() != 1 || changed.Load() != 0 {
		t.Fatal("device sign-out must not change the password")
	}
}

func passwordChange(csrf, action, current, password string) url.Values {
	return url.Values{
		"_token": {csrf}, "action": {action}, "current_password": {current},
		"password": {password}, "password_confirmation": {password},
	}
}

func TestStarterHostSecurityPassword(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, action, message string
		revoke, fail          bool
	}{
		{"keep", "change_password", "Password changed. Your API tokens are still valid.", false, false},
		{"revoke", "change_password_and_revoke", "Password changed. All your API tokens were revoked.", true, false},
		{
			"partial", "change_password_and_revoke",
			"Password changed. Could not revoke your API tokens. Retry revocation in API tokens.", false, true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var changes atomic.Int32
			app := hostSecurityApp(t, nil, laravel.Listen(func(context.Context, auth.PasswordUpdated[models.User]) error {
				changes.Add(1)
				return nil
			}))
			first := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
			other := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
			tokens := []string{issueStarterHostToken(t, app, "First"), issueStarterHostToken(t, app, "Second")}
			foreign := app.PostJSON("/api/tokens", map[string]any{
				"email": "editor@example.test", "password": seeders.DemoPassword, "name": "Other owner", "scopes": []string{"profile:read"},
			}).AssertCreated().JSON[struct {
				Token string `json:"token"`
			}]().Token
			csrf := first.Get(hostSecurityURL).AssertOK().Request.Session().Token()
			const fresh = "new-local-password"
			wrong := passwordChange(csrf, tt.action, "wrong-current", fresh)
			res := first.Post(hostSecurityURL, wrong).AssertStatus(http.StatusUnprocessableEntity).
				AssertProp("accountSecurity.message", "The current password is incorrect.").
				AssertProp("accountSecurityMessages.ru", "Текущий пароль указан неверно.").
				AssertPropMissing("accountSecurityCompleted")
			if strings.Contains(res.Body, fresh) || strings.Contains(res.Body, "wrong-current") || changes.Load() != 0 {
				t.Fatal("a rejected change persisted or exposed input")
			}
			other.Get(hostSecurityURL).AssertOK()
			checkHostTokens(t, app, tokens, false)
			if tt.fail {
				_, err := db.Exec(app.Context(), `CREATE TRIGGER refuse_revoke BEFORE DELETE ON personal_access_tokens
					BEGIN SELECT RAISE(ABORT, 'fixture: revocation unavailable'); END`)
				if err != nil {
					t.Fatal(err)
				}
			}
			form := passwordChange(csrf, tt.action, seeders.DemoPassword, fresh)
			form.Set("user_id", "2")
			first.Post(hostSecurityURL, form).AssertStatus(http.StatusSeeOther).AssertRedirect(hostSecurityURL)
			page := first.Get(hostSecurityURL).AssertOK().AssertProp("accountSecurity.message", tt.message).
				AssertProp("accountSecurityMessages.en", tt.message)
			if strings.Contains(page.Body, fresh) || strings.Contains(page.Body, "fixture: revocation unavailable") {
				t.Fatal("password or storage failure exposed to the client")
			}
			other.Get(hostSecurityURL).AssertRedirect("/login")
			hostBrowser(t, app, seeders.DemoEmail, fresh).Get(hostSecurityURL).AssertOK()
			if tt.fail {
				checkPartialRevocationLocale(t, first, page)
			}
			first.Get(hostSecurityURL).AssertOK().AssertPropMissing("accountSecurity.message").
				AssertPropMissing("accountSecurityMessages").AssertPropMissing("accountSecurityCompleted").
				AssertPropCount("accountSecurity.sections.1.buttons", 2)
			form.Set("_token", page.Request.Session().Token())
			first.Post(hostSecurityURL, form).AssertStatus(http.StatusUnprocessableEntity)
			checkHostTokens(t, app, tokens, tt.revoke)
			if tt.fail {
				page.AssertPropMissing("accountSecurity.sections.1.buttons").
					AssertProp("accountSecurity.sections.1.links.0.url", hostTokensURL)
				if _, err := db.Exec(app.Context(), "DROP TRIGGER refuse_revoke"); err != nil {
					t.Fatal(err)
				}
				first.WithHeader("X-CSRF-TOKEN", form.Get("_token")).PostJSON(hostTokensURL+"/revoke-all",
					map[string]any{"current": fresh}).AssertOK()
				checkHostTokens(t, app, tokens, true)
			}
			if changes.Load() != 1 {
				t.Fatalf("got %d password updates, want one", changes.Load())
			}
			app.WithToken(foreign).Get("/api/me").AssertOK().AssertJSONPath("user.email", "editor@example.test")
		})
	}
}

func checkPartialRevocationLocale(t *testing.T, client *laraveltest.Client, page *webtest.Response) {
	t.Helper()
	page.AssertProp("accountSecurityCompleted", "change-password").
		AssertProp("accountSecurityMessages.ru", "Пароль изменён. Не удалось отозвать API-токены. "+
			"Повторите отзыв в разделе «API-токены».")
	client.WithHeader("X-CSRF-TOKEN", page.Request.Session().Token()).
		PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK()
	// Inertia keeps the result for this tab and refreshes the form labels.
	page.ReloadOnly("locale", "localeRevision", "feedbackMessages").AssertOK().
		AssertPropMissing("accountSecurityMessages").AssertPropMissing("accountSecurityCompleted").
		AssertProp("accountSecurity.sections.1.id", "change-password").
		AssertProp("accountSecurity.sections.1.links.0.url", hostTokensURL).
		AssertProp("accountSecurity.sections.1.links.0.label", "Управление моими API-токенами")
}

func checkHostTokens(t *testing.T, app *laraveltest.Client, tokens []string, revoked bool) {
	t.Helper()
	for _, token := range tokens {
		response := app.WithToken(token).Get("/api/me")
		if revoked {
			response.AssertUnauthorized()
		} else {
			response.AssertOK().AssertJSONPath("user.email", seeders.DemoEmail)
		}
	}
}

func TestStarterHostSecurityAccessWithoutTokens(t *testing.T) {
	t.Parallel()
	const path = "/office/settings/security"
	app := hostSecurityApp(t, map[string]string{"FLINT_BASE_PATH": "/office", "FLINT_DEMO_API_TOKENS": "false"})
	app.WithoutRedirects().Get(path).AssertRedirect("/login")
	reader := hostBrowser(t, app, "reader@example.test", seeders.DemoPassword)
	csrf := reader.Get(path).AssertForbidden().Request.Session().Token()
	reader.Post(path, passwordChange(csrf, "change_password", seeders.DemoPassword, "another-password")).AssertForbidden()
	hostBrowser(t, app, "reader@example.test", seeders.DemoPassword)
	client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	other := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	page := client.Get(path).AssertOK().AssertProp("accountSecurity.action", path).
		AssertPropCount("accountSecurity.sections.1.buttons", 1)
	csrf = page.Request.Session().Token()
	client.Post(path, passwordChange(csrf, "change_password_and_revoke", seeders.DemoPassword, "another-password")).
		AssertStatus(http.StatusUnprocessableEntity)
	other.Get(path).AssertOK()
	client.Post(path, url.Values{
		"_token": {csrf}, "action": {"logout_other_devices"}, "current_password": {seeders.DemoPassword},
	}).AssertRedirect(path)
	other.Get(path).AssertRedirect("/login")
	current := client.Get(path).AssertOK().AssertProp("accountSecurity.message", "Signed out on other devices.")
	form := passwordChange(current.Request.Session().Token(), "change_password", seeders.DemoPassword, "another-password")
	client.Post(path, form).AssertRedirect(path)
	client.Get(path).AssertOK().AssertProp("accountSecurity.message", "Password changed.")
}

func TestStarterHostSecurityRequiresPanelAdmission(t *testing.T) {
	t.Parallel()
	app := hostSecurityApp(t, map[string]string{"FLINT_HOST_2FA_REQUIRED": "true"})
	client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	page := client.Get(hostSecurityURL).AssertRedirect("/admin/settings/two-factor")
	token := issueStarterHostToken(t, app, "Preserved")
	csrf := page.Request.Session().Token()
	client.Post(hostSecurityURL, passwordChange(csrf, "change_password_and_revoke", seeders.DemoPassword, "another-password")).
		AssertForbidden()
	assertStarterHostToken(t, app, token, "Preserved")
	hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
}

func TestStarterHostSecurityWithoutPersonalTokenModule(t *testing.T) {
	t.Parallel()
	env := databaseEnv(t, "cookie").With(map[string]string{"BCRYPT_ROUNDS": "4"})
	options, _ := bootstrap.BuildWithModules(env, func(modules []flint.Module) []flint.Module {
		return slices.DeleteFunc(modules, func(m flint.Module) bool { return m.ID == "flint.api-tokens" })
	})
	app := laraveltest.New(t, options)
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()
	token := issueStarterHostToken(t, app, "Standalone")
	client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	client.Get(hostTokensURL).AssertNotFound()
	page := client.Get(hostSecurityURL).AssertOK().AssertPropCount("accountSecurity.sections.1.buttons", 1)
	csrf := page.Request.Session().Token()
	client.Post(hostSecurityURL, passwordChange(csrf, "change_password_and_revoke", seeders.DemoPassword, "another-password")).
		AssertStatus(http.StatusUnprocessableEntity)
	assertStarterHostToken(t, app, token, "Standalone")
	hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
}

func TestStarterHostSecurityLocale(t *testing.T) {
	t.Parallel()
	app := hostSecurityApp(t, nil)
	client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
	settings := client.Get(hostTokensURL).AssertOK().Prop[[]struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Inertia bool   `json:"inertia"`
	}]("settingsItems")
	found := false
	for _, item := range settings {
		if item.URL == hostSecurityURL && item.Title == "Password and sessions" && item.Inertia {
			found = true
		}
	}
	if !found {
		t.Fatal("expected an Inertia link to the host security page in personal settings")
	}
	page := client.Get(hostSecurityURL).AssertOK().Reload().AssertOK().
		AssertProp("profile.logoutUrl", "/logout").AssertProp("accountSecurity.title", "Password and sessions")
	csrf := page.Request.Session().Token()
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK()
	// Match the clients' partial language switch. Unrequested props stay in place.
	page.ReloadOnly("locale", "localeRevision", "feedbackMessages").
		AssertOK().AssertProp("locale", "ru").AssertPropMissing("profile").
		AssertProp("accountSecurity.title", "Пароль и сеансы").
		AssertProp("accountSecurity.sections.1.buttons.1.label", "Сменить пароль и отозвать все мои API-токены")
}
