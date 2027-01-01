package flint_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTwoFactorHostLimitsAndRecovery(t *testing.T) {
	t.Parallel()
	const settings = "/admin/settings/two-factor"
	const challenge = "/two-factor-challenge"
	const recovery = "/account/recover"
	const email = "limits@example.test"
	const password = "  test-pass-123  "
	app, _ := newTwoFactorTestApp(t, true)
	seedTwoFactorUser(t, app.Context(), email, password, true)
	now := time.Now().Truncate(time.Second)
	app.TravelTo(now)
	client := app.WithoutRedirects()
	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	credentials := url.Values{"_token": {csrf}, "email": {email}, "password": {password}}
	client.Post("/login", credentials).AssertRedirect("/admin")
	before := client.Get(settings).AssertOK()
	csrf = before.Request.Session().Token()
	field := before.Prop[string]("accountSecurity.sections.0.inputs.0.name")
	client.Post(settings, url.Values{"_token": {csrf}, "action": {"enable"}, field: {strings.TrimSpace(password)}}).
		AssertUnprocessable()
	client.Post(settings, url.Values{"_token": {csrf}, "action": {"enable"}, field: {password}}).
		AssertRedirect(settings + "/setup")
	before.AssertProp("accountSecurity.sections.0.inputs.0.name", "current_password")
	setup := client.Get(settings + "/setup").AssertOK()
	key := parseGuestDocument(t, setup.Body).View.Key
	csrf = setup.Request.Session().Token()
	result := client.Post(settings+"/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {totpCodeForSecret(t, key, now)},
	}).AssertOK()
	codes := parseGuestDocument(t, result.Body).View.Codes
	if len(codes) != 8 {
		t.Fatal("missing initial recovery codes")
	}
	page := client.Get(settings).AssertOK().AssertProp("accountSecurity.sections.0.links.0.url", recovery).
		AssertProp("accountSecurity.sections.0.links.0.label", "Replace authenticator")
	csrf = page.Request.Session().Token()
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK()
	page.ReloadOnly("locale", "localeRevision", "feedbackMessages", "localeMessages").
		AssertOK().AssertProp("locale", "ru").AssertPropMissing("settingsItems").
		AssertProp("accountSecurity.sections.0.links.0.label", "Заменить приложение-аутентификатор").
		AssertProp("accountSecurity.sections.0.inputs.0.label", "Текущий пароль")
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/locale", map[string]string{"locale": "en"}).AssertOK()
	client.Post(settings, url.Values{"_token": {csrf}, "action": {"disable"}, field: {password}}).
		AssertStatus(http.StatusForbidden)
	client.Post("/logout", url.Values{"_token": {csrf}}).AssertRedirect("/login")
	csrf = client.Get("/login").AssertOK().Request.Session().Token()
	wrong := func() {
		t.Helper()
		client.WithHeader("Accept", "application/json").Post("/login", url.Values{
			"_token": {csrf}, "email": {email}, "password": {"wrong"},
		}).AssertStatus(http.StatusUnprocessableEntity)
	}
	for range 4 {
		wrong()
	}
	credentials.Set("_token", csrf)
	client.Post("/login", credentials).AssertRedirect(challenge)
	client.Get("/admin").AssertRedirect("/login")
	for range 7 {
		client.Get(challenge).AssertOK()
	}
	pending := client.Get(challenge + "?lang=ru").AssertOK()
	links := parseGuestDocument(t, pending.Body).View.Links
	if len(links) != 2 || links[0].URL != recovery || links[0].Label != "Я потерял телефон" {
		t.Fatal("missing host recovery link")
	}
	csrf = pending.Request.Session().Token()
	// Correct credentials clear the password counter before starting a challenge.
	for range 5 {
		wrong()
	}
	// Five per minute replenishes one slot every 12 seconds.
	app.TravelTo(now.Add(5 * time.Second))
	credentials.Set("_token", csrf)
	client.WithHeader("Accept", "application/json").Post("/login", credentials).AssertStatus(http.StatusTooManyRequests).
		AssertHeader("Retry-After", "7")
	for range 5 {
		client.Post(challenge, url.Values{"_token": {csrf}, "code": {"wrong"}}).AssertStatus(http.StatusUnprocessableEntity)
	}
	app.TravelTo(now.Add(8 * time.Second))
	valid := url.Values{"_token": {csrf}, "code": {codes[0]}}
	limited := client.Post(challenge+"?lang=en", valid).AssertStatus(http.StatusTooManyRequests).AssertHeader("Retry-After", "9")
	if !strings.Contains(parseGuestDocument(t, limited.Body).View.Message, "9 seconds") {
		t.Fatal("missing retry duration")
	}
	client.Get("/admin").AssertRedirect("/login")
	app.TravelTo(now.Add(17 * time.Second))
	client.Post(challenge, valid).AssertRedirect("/admin")
	client.Get(settings).AssertOK().AssertSee("Unused recovery codes remaining: 7.")
}
