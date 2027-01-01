package e2etest_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

const (
	verifyIdentity       = "/admin/settings/confirm"
	confirmedAction      = "/admin/publish"
	spacedPassword       = "  " + recoveryPassword + "  "
	currentPasswordField = "current_password"
)

func confirmationPanel(cfg flint.Config, action web.Handler, modules ...flint.Module) *flint.Panel {
	setting, guard := adminauth.RecentConfirmation(15 * time.Minute)
	return flint.New(cfg, append(modules, flint.Settings(), setting, flint.Module{
		ID: "host.commands", Routes: []flint.Route{
			flint.Post("/publish", action).WithMiddleware(guard),
		},
	})...)
}

type confirmationUser struct {
	ID              int64
	Email, Password string
}

func (confirmationUser) AuthIdentifier() string    { return "42" }
func (u confirmationUser) AuthPassword() string    { return u.Password }
func (confirmationUser) AuthRememberToken() string { return "" }

// Exercise the native session and its clock. A password in the action itself
// must not confirm it, and confirmation cannot stand in for the handler policy.
func TestRecentConfirmationHost(t *testing.T) {
	t.Parallel()
	const (
		confirm = "/staff/ops/settings/confirm"
		publish = "/staff/ops/publish"
	)
	var writes int
	allowed := true
	panel := confirmationPanel(flint.Config{BasePath: "/staff/ops", Authorize: authorizeStaff}, func(*web.Request) *web.Response {
		if !allowed {
			return web.Abort(http.StatusForbidden)
		}
		writes++
		return web.NoContent()
	})
	opts := appearanceAppOptions(t, panel, "confirm_host_")
	opts.Routes.Web = func(routes *routing.Router, _ *config.Config) {
		routes.Get("/host-confirm", func(*web.Request) *web.Response { return web.NoContent() }).Name("password.confirm")
		routes.Get("/return", func(*web.Request) *web.Response { return auth.RedirectIntended("/safe") })
	}
	opts.Middleware = func(m *laravel.Middleware, _ *config.Config) {
		m.Web.Append(auth.Session[confirmationUser]{})
	}
	app := laraveltest.New(t, opts, laraveltest.Env(map[string]string{"BCRYPT_ROUNDS": "4"})).FreezeSecond()
	digest, err := hash.Make(app.Context(), spacedPassword)
	if err != nil {
		t.Fatal(err)
	}
	user := &confirmationUser{ID: 42, Password: digest}
	client := app.ActingAs(user).WithoutRedirects()
	client.WithHeader("Accept", "text/html").WithHeader("Referer", publish).Post(publish, nil).AssertRedirect(confirm)
	client.WithHeader("X-Inertia", "true").Post(publish, nil).AssertRedirect(confirm)
	client.Get("/return").AssertRedirect("/safe")
	client.PostJSON(publish, map[string]string{currentPasswordField: spacedPassword}).AssertStatus(http.StatusLocked).
		AssertJSONPath("code", "confirmation_required")
	client.WithHeader("X-Flint-Locale", "ru").PostJSON(publish, nil).AssertStatus(http.StatusLocked).
		AssertJSONPath("message", "Подтвердите личность в настройках и повторите действие.")
	credentials := map[string]string{"action": "confirm", "current": "wrong-password"}
	for range 8 {
		client.PostJSON(confirm, credentials).AssertUnprocessable()
	}
	credentials["current"] = spacedPassword
	client.PostJSON(confirm, credentials).AssertStatus(http.StatusTooManyRequests).AssertHeaderPresent("Retry-After")
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	app.Travel(time.Minute)
	page := client.Get(confirm).AssertOK().AssertInertia("Flint/Settings/Security").
		AssertProp("accountSecurity.action", confirm).AssertProp("accountSecurity.activeSettingsUrl", confirm).
		AssertProp("accountSecurity.sections.0.inputs.0.autocomplete", "current-password")
	field := page.Prop[string]("accountSecurity.sections.0.inputs.0.name")
	form := url.Values{"_token": {page.Request.Session().Token()}, "action": {"confirm"}, field: {recoveryPassword}}
	bad := client.Post(confirm, form).AssertUnprocessable()
	assertConfirmationPrivate(t, bad, recoveryPassword)
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	form.Set(field, spacedPassword)
	client.WithHeader("X-Inertia", "true").Post(confirm, form).AssertStatus(http.StatusBadRequest)
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	form.Set("current", recoveryPassword)
	client.Post(confirm, form).AssertUnprocessable()
	form.Del("current")
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	client.WithHeader("Referer", publish).Post(confirm, form).AssertRedirect(confirm)
	page.AssertProp("accountSecurity.sections.0.inputs.0.name", currentPasswordField)
	ready := client.Get(confirm).AssertOK().AssertProp("accountSecurity.message",
		"Identity confirmed. Return to the action and submit it again.")
	assertConfirmationPrivate(t, ready, recoveryPassword)
	app.NewBrowser().ActingAs(user).PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	allowed = false
	client.PostJSON(publish, nil).AssertForbidden()
	if writes != 0 {
		t.Fatal("confirmation replayed the action or bypassed revoked access")
	}
	allowed = true
	app.Travel(-time.Second)
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	app.Travel(15 * time.Minute)
	client.PostJSON(publish, nil).AssertNoContent()
	app.Travel(time.Second)
	client.PostJSON(publish, nil).AssertStatus(http.StatusLocked)
	if writes != 1 {
		t.Fatalf("got %d writes, want one explicit submission", writes)
	}
	// Older clients still submit current as a JSON field.
	client.PostJSON(confirm, credentials).AssertNoContent()
}

func assertConfirmationPrivate(t *testing.T, response *webtest.Response, secrets ...string) {
	t.Helper()
	payload := guestInertiaPayload(t, response.Body)
	if strings.Contains(payload, response.Request.Session().Token()) {
		t.Fatal("CSRF token in page props")
	}
	for _, secret := range secrets {
		if strings.Contains(response.Body, secret) || strings.Contains(response.Header.Get("Location"), secret) ||
			strings.Contains(string(response.Request.Session().Encode()), secret) {
			t.Fatal("a submitted credential escaped the confirmation form")
		}
	}
}

func withConfirmationBrowser(t *testing.T, app *laraveltest.Client, panel *flint.Panel, visit func(*webtest.Client)) {
	t.Helper()
	err := panel.RunServerRuntime(app.Context(), func(context.Context) error {
		visit(app.Client.WithoutRedirects())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Exercise the real input middleware, persisted locale and Inertia partial
// reloads on both settings pages sharing the independent session.
func TestRecentConfirmationIndependentForms(t *testing.T) {
	t.Parallel()
	panel := confirmationPanel(flint.Config{}, func(*web.Request) *web.Response { return web.NoContent() },
		adminauth.Module(adminauth.Config{Security: adminauth.SecurityConfig{MFA: adminauth.MFAOptional}}), flint.Locale())
	app := startPolicyBrowser(t, appearanceAppOptions(t, panel, policyPrefix), false)
	withConfirmationBrowser(t, app, panel, func(client *webtest.Client) {
		policyLogin(t, client, recoveryLogin, false).AssertRedirect("/admin")
		change := client.Get(securityPath).AssertOK().AssertProp("accountSecurity.sections.0.inputs.2.name", "password_confirmation")
		update := url.Values{
			"_token": {change.Request.Session().Token()}, "action": {"password"}, currentPasswordField: {recoveryPassword},
			"password": {spacedPassword}, "password_confirmation": {spacedPassword},
		}
		update.Set("confirm", recoveryPassword)
		client.Post(securityPath, update).AssertUnprocessable()
		update.Del("confirm")
		client.Post(securityPath, update).AssertRedirect(recoveryLogin)
		login := client.Get(recoveryLogin).AssertOK()
		credentials := adminCredentials(login.Request.Session().Token())
		credentials.Set("password", spacedPassword)
		client.Post(recoveryLogin, credentials).AssertRedirect("/admin")
		confirm := client.Get(verifyIdentity).AssertOK().AssertProp("accountSecurity.title", "Confirm your identity").
			AssertPropMissing("accountSecurityMessages")
		settings := client.Get(securityPath).AssertOK().AssertProp("accountSecurity.sections.0.title", "Change password")
		token := settings.Request.Session().Token()
		client.WithHeader("X-CSRF-TOKEN", token).PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK()
		reload := func(page *webtest.Response) *webtest.Response {
			t.Helper()
			return page.ReloadOnly("locale", "localeRevision", "feedbackMessages").AssertOK().
				AssertProp("locale", "ru").AssertPropMissing("settingsItems").
				AssertProp("accountSecurity.sections.0.inputs.0.label", "Текущий пароль")
		}
		reload(confirm).AssertProp("accountSecurity.title", "Подтверждение личности").
			AssertProp("accountSecurity.sections.0.buttons.0.label", "Подтвердить")
		reload(settings).AssertProp("accountSecurity.sections.0.title", "Изменить пароль").
			AssertProp("accountSecurity.sections.1.inputs.0.name", currentPasswordField)
		form := url.Values{"_token": {token}, "action": {"confirm"}, currentPasswordField: {spacedPassword}}
		client.Post(verifyIdentity, form).AssertRedirect(verifyIdentity)
		ready := client.Get(verifyIdentity).AssertOK().
			AssertProp("accountSecurity.message", "Личность подтверждена. Вернитесь и повторите действие.").
			AssertProp("accountSecurityMessages.en", "Identity confirmed. Return to the action and submit it again.")
		assertConfirmationPrivate(t, ready, recoveryPassword)
		client.WithHeader("X-CSRF-TOKEN", token).PostJSON("/admin/locale", map[string]string{"locale": "en"}).AssertOK()
		ready.ReloadOnly("locale", "localeRevision", "feedbackMessages").AssertOK().
			AssertProp("accountSecurity.title", "Confirm your identity").AssertPropMissing("accountSecurityMessages")
		client.Post(confirmedAction, url.Values{"_token": {token}}).AssertNoContent()
		form.Set("action", "setup_factor")
		form.Set(currentPasswordField, recoveryPassword)
		failed := client.Post(securityPath, form).AssertUnprocessable()
		assertConfirmationPrivate(t, failed, recoveryPassword)
		form.Set(currentPasswordField, spacedPassword)
		client.Post(securityPath, form).AssertRedirect(factorPath)
	})
}

func TestRecentConfirmationIndependentMFA(t *testing.T) {
	t.Parallel()
	var writes int
	panel := confirmationPanel(flint.Config{Client: flint.Vue}, func(*web.Request) *web.Response {
		writes++
		return web.NoContent()
	}, adminauth.Module(adminauth.Config{Security: adminauth.SecurityConfig{MFA: adminauth.MFARequired}}))
	app := startPolicyBrowser(t, appearanceAppOptions(t, panel, policyPrefix), false)
	withConfirmationBrowser(t, app, panel, func(client *webtest.Client) {
		cookie, codes := enrollSSOBrowserTOTP(t, client)
		page := sendAdminCookieRequest(t, client, http.MethodGet, verifyIdentity, nil, cookie).AssertOK()
		sections := accountSecuritySections(t, page)
		if len(sections) != 1 || !sections[0].requiresCode() || !sections[0].hasAction("confirm") {
			t.Fatal("MFA confirmation requires a password and a verification code")
		}
		token := page.Request.Session().Token()
		command := url.Values{"_token": {token}}
		form := url.Values{"_token": {token}, "action": {"confirm"}, currentPasswordField: {recoveryPassword}}
		send := func(target string, data url.Values) *webtest.Response {
			t.Helper()
			return sendAdminCookieRequest(t, client, http.MethodPost, target, data, cookie)
		}
		send(verifyIdentity, form).AssertUnprocessable()
		form.Set("code", codes[0])
		send(confirmedAction, form).AssertStatus(http.StatusLocked)
		form.Del("_token")
		send(verifyIdentity, form).AssertStatus(419)
		form.Set("_token", token)
		send(confirmedAction, command).AssertStatus(http.StatusLocked)
		form.Set(currentPasswordField, "wrong-password")
		bad := send(verifyIdentity, form).AssertUnprocessable()
		assertConfirmationPrivate(t, bad, form.Get(currentPasswordField), codes[0])
		send(confirmedAction, command).AssertStatus(http.StatusLocked)
		form.Set(currentPasswordField, recoveryPassword)
		send(verifyIdentity, form).AssertRedirect(verifyIdentity)
		ready := sendAdminCookieRequest(t, client, http.MethodGet, verifyIdentity, nil, cookie).AssertOK()
		assertConfirmationPrivate(t, ready, recoveryPassword, codes[0])
		if writes != 0 {
			t.Fatal("a rejected action or confirmation mutated state")
		}

		// A second login by the same administrator must start unconfirmed.
		const factorPath = "/admin/auth/factor"
		pending := policyLogin(t, client, recoveryLogin, false).AssertRedirect(factorPath)
		proof := url.Values{"_token": {pending.Request.Session().Token()}, "action": {"confirm"}, "code": {codes[1]}}
		login := sendAdminCookieRequest(t, client, http.MethodPost, factorPath, proof, flintWireCookie(t, pending)).
			AssertRedirect("/admin")
		second := flintWireCookie(t, login)
		other := url.Values{"_token": {login.Request.Session().Token()}}
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, other, second).AssertStatus(http.StatusLocked)

		app.Travel(15*time.Minute - time.Second)
		send(confirmedAction, command).AssertNoContent()
		app.Travel(time.Second)
		send(confirmedAction, command).AssertStatus(http.StatusLocked)
		send(verifyIdentity, form).AssertUnprocessable() // consumed recovery code
		send(confirmedAction, command).AssertStatus(http.StatusLocked)
		if writes != 1 {
			t.Fatalf("expected one explicit command, got %d", writes)
		}
	})
}

func TestRecentConfirmationSecurityVersion(t *testing.T) {
	t.Parallel()
	var writes int
	panel := confirmationPanel(flint.Config{}, func(*web.Request) *web.Response {
		writes++
		return web.NoContent()
	}, adminauth.Module())
	app := startPolicyBrowser(t, appearanceAppOptions(t, panel, policyPrefix), false)
	withConfirmationBrowser(t, app, panel, func(client *webtest.Client) {
		signed := policyLogin(t, client, recoveryLogin, false).AssertRedirect("/admin")
		cookie := flintWireCookie(t, signed)
		form := url.Values{"_token": {signed.Request.Session().Token()}, "current": {recoveryPassword}, "action": {"confirm"}}
		sendAdminCookieRequest(t, client, http.MethodPost, verifyIdentity, form, cookie).AssertRedirect(verifyIdentity)
		const update = "UPDATE pol_admin_accounts SET security_version = security_version + 1 WHERE id = 1"
		if _, err := db.Exec(app.Context(), update); err != nil {
			t.Fatal(err)
		}
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, url.Values{"_token": {form.Get("_token")}}, cookie).
			AssertRedirect(recoveryLogin)
		if writes != 0 {
			t.Fatal("stale confirmation survived a security version change")
		}
	})
}

func TestRecentConfirmationSSOOnly(t *testing.T) {
	t.Parallel()
	var writes int
	provider := &testSSOProvider{mfa: true}
	panel := confirmationPanel(flint.Config{}, func(*web.Request) *web.Response {
		writes++
		return web.NoContent()
	}, adminauth.Module(adminauth.Config{
		Security:   adminauth.SecurityConfig{MFA: adminauth.MFARequired},
		SignInMode: adminauth.SignInSSOOnly,
		OwnerSSO:   &adminauth.SSOIdentity{Issuer: stubIssuer, Subject: stubSubject},
		Providers:  []adminauth.SSOProvider{{Key: "default", Label: "SSO", Adapter: provider}},
	}))
	app := laraveltest.New(t, appearanceAppOptions(t, panel, "confirm_sso_"),
		laraveltest.Env(map[string]string{"APP_URL": recoveryOrigin})).FreezeSecond()
	app.Command("migrate --force").AssertSuccessful()
	withConfirmationBrowser(t, app, panel, func(client *webtest.Client) {
		page := sendAdminCookieRequest(t, client, http.MethodGet, ssotestPath, nil).AssertOK()
		guest := flintWireCookie(t, page)
		sendTestSSOBegin(t, client, guest, false)
		signed := sendAdminCookieRequest(t, client, http.MethodGet, adminauth.SSOCallback, nil, guest).AssertRedirect("/admin")
		cookie := flintWireCookie(t, signed)
		confirmation := sendAdminCookieRequest(t, client, http.MethodGet, verifyIdentity, nil, cookie).AssertOK().
			AssertPropMissing("accountSecurity.sections.0.inputs")
		link := confirmation.Prop[string]("accountSecurity.loginUrl")
		if !strings.HasPrefix(link, ssotestPath+"?") || !strings.Contains(link, "fresh=1") {
			t.Fatal("SSO confirmation must request a fresh sign-in")
		}
		confirmation.ReloadOnly("locale", "localeRevision", "feedbackMessages").AssertOK().
			AssertProp("accountSecurity.loginUrl", link).AssertPropMissing("accountSecurity.sections.0.inputs")
		form := url.Values{"_token": {signed.Request.Session().Token()}, "action": {"confirm"}, "current": {recoveryPassword}}
		sendAdminCookieRequest(t, client, http.MethodPost, verifyIdentity, form, cookie).AssertUnprocessable()
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, form, cookie).AssertStatus(http.StatusLocked)

		submitTestSSOForm(t, client, cookie, link).AssertRedirect(adminauth.SSOCallback)
		fresh := sendAdminCookieRequest(t, client, http.MethodGet, adminauth.SSOCallback, nil, cookie).AssertRedirect(verifyIdentity)
		provider.verified.Deadline = app.Now().Add(time.Hour)
		cookie = flintWireCookie(t, fresh)
		command := url.Values{"_token": {fresh.Request.Session().Token()}}
		proof := url.Values{"_token": {command.Get("_token")}, "action": {"confirm"}}
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, command, cookie).AssertStatus(http.StatusLocked)
		app.Travel(4 * time.Minute)
		sendAdminCookieRequest(t, client, http.MethodPost, verifyIdentity, proof, cookie).AssertRedirect(verifyIdentity)
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, command, cookie).AssertNoContent()
		app.Travel(time.Minute)
		sendAdminCookieRequest(t, client, http.MethodPost, confirmedAction, command, cookie).AssertStatus(http.StatusLocked)
		sendAdminCookieRequest(t, client, http.MethodPost, verifyIdentity, proof, cookie).AssertUnprocessable()
		if writes != 1 {
			t.Fatalf("SSO confirmation should allow only the explicit fresh command, got %d", writes)
		}
	})
}
