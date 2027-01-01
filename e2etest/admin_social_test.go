package e2etest_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth/social"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	flintadminauth "github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
)

const (
	socialStart   = "/admin/auth/social/github"
	socialReturn  = socialStart + "/callback"
	socialSubject = "stable-id"
)

func socialFixture(t *testing.T, policy flintadminauth.MFAPolicy, enroll, verified bool) (
	*laraveltest.Client, context.Context, adminauth.Account, string,
) {
	t.Helper()
	provider := flintadminauth.SocialProvider{Driver: social.GitHub, Label: "GitHub"}
	if verified {
		provider.VerifyMFA = func(_ context.Context, subject string, token social.Token) (bool, error) {
			if subject != socialSubject || token.Access != "this-exchange" {
				return false, errors.New("invalid assertion")
			}
			return true, nil
		}
	}
	settings := flintadminauth.SecurityConfig{MFA: policy}
	providers := []flintadminauth.SocialProvider{provider}
	module := flintadminauth.Module(flintadminauth.Config{SocialProviders: providers, Security: settings})
	// Changing the caller's list after registration must not change the login policy.
	providers[0] = flintadminauth.SocialProvider{}
	panel := flint.New(flint.Config{}, module)
	app := newRealtimeSSOBrowser(t, panel, recoveryEmail)
	if err := panel.Auth().ReadySSO(app.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := panelstore.WithPrefix(app.Context(), "test_realtime_sso_")
	a, err := adminauth.FindEmail(ctx, recoveryEmail)
	if err != nil {
		t.Fatal(err)
	}
	var recovery string
	if enroll {
		recovery = enrollSocialFactor(t, ctx, &a)[0]
	}
	_, source := provider.Settings(ctx, "")
	if err := adminauth.LinkSSO(ctx, settings, a, "fixture", "github", source, socialSubject,
		func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	return app, ctx, a, recovery
}

func enrollSocialFactor(t *testing.T, ctx context.Context, a *adminauth.Account) []string {
	t.Helper()
	id, err := adminauth.BeginFactor(ctx, *a)
	if err != nil {
		t.Fatal(err)
	}
	secret := adminauth.NewTOTP()
	codes, err := adminauth.CompleteFactor(ctx, adminauth.Settings{MFA: adminauth.Optional}, *a, id,
		adminauth.FactorTOTP, secret, browserTOTP(t, secret), "")
	if err != nil || len(codes) != 8 {
		t.Fatal("enroll social factor", err)
	}
	a.SecurityVersion++
	return codes
}

func checkSocialReplacement(t *testing.T, owner factorOwner, current *http.Cookie) {
	t.Helper()
	form := url.Values{"action": {"setup_factor"}, "current": {"wrong"}}
	owner.post(t, current, securityPath, form).AssertStatus(http.StatusUnprocessableEntity)
	form.Set("current", recoveryPassword)
	owner.post(t, current, securityPath, form).AssertRedirect(factorPath)
	owner.post(t, current, factorPath, url.Values{"action": {"cancel"}}).AssertRedirect(securityPath)
}

func TestSocialMFA(t *testing.T) {
	for _, tc := range []struct {
		name             string
		mode             flintadminauth.MFAPolicy
		enroll, verified bool
		target           string
	}{
		{"off", flintadminauth.MFAOff, false, false, "/admin"},
		{"off-enrolled", flintadminauth.MFAOff, true, false, "/admin"},
		{"optional", flintadminauth.MFAOptional, false, false, "/admin"},
		{"optional-local", flintadminauth.MFAOptional, true, false, realtimeFactorEndpoint},
		{"optional-external", flintadminauth.MFAOptional, true, true, "/admin"},
		{"required-no-factor", flintadminauth.MFARequired, false, false, ""},
		{"required-local", flintadminauth.MFARequired, true, false, realtimeFactorEndpoint},
		{"required-external", flintadminauth.MFARequired, false, true, "/admin"},
		{"required-both", flintadminauth.MFARequired, true, true, "/admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, ctx, a, recovery := socialFixture(t, tc.mode, tc.enroll, tc.verified)
			profile := &social.Profile{ID: socialSubject, Token: social.Token{Access: "this-exchange"}, EmailVerified: true}
			client := app.FakeSocial(social.GitHub, profile).Client.WithoutRedirects()
			start := sendAdminCookieRequest(t, client, http.MethodGet, socialStart, nil).
				AssertRedirect("https://social.fake/github/authorize")
			login := sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, flintWireCookie(t, start))
			if tc.target == "" {
				login.AssertForbidden()
				return
			}
			login.AssertRedirect(tc.target)
			active := flintWireCookie(t, login)
			if tc.target == realtimeFactorEndpoint {
				page := sendAdminCookieRequest(t, client, http.MethodGet, tc.target, nil, active).AssertOK()
				form := url.Values{"_token": {page.Request.Session().Token()}, "action": {"confirm"}, "code": {recovery}}
				sendAdminCookieRequest(t, client, http.MethodPost, realtimeAuthEndpoint, form, active).AssertForbidden()
				sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, active).AssertRedirect(recoveryLogin)
				if tc.mode == flintadminauth.MFAOptional {
					if err := adminauth.UnlinkSSO(ctx, adminauth.Settings{}, a, "github", recoveryPassword, ""); err != nil {
						t.Fatal(err)
					}
					sendAdminCookieRequest(t, client, http.MethodPost, tc.target, form, active).AssertForbidden()
					return
				}
				login = sendAdminCookieRequest(t, client, http.MethodPost, tc.target, form, active).AssertRedirect("/admin")
				active = flintWireCookie(t, login)
				checkSocialReplacement(t, factorOwner{client: client}, active)
			}
			page := sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, active).AssertOK()
			form := url.Values{"_token": {page.Request.Session().Token()}}
			sendAdminCookieRequest(t, client, http.MethodPost, realtimeAuthEndpoint, form, active).AssertStatus(http.StatusNoContent)
			if err := adminauth.UnlinkSSO(ctx, adminauth.Settings{}, a, "github", recoveryPassword, ""); err != nil {
				t.Fatal(err)
			}
			sendAdminCookieRequest(t, client, http.MethodPost, realtimeAuthEndpoint, form, active).AssertForbidden()
			sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, active).AssertRedirect(recoveryLogin)
		})
	}
}

func TestSocialExpiredAndInvalidEvidence(t *testing.T) {
	t.Parallel()
	app, _, account, _ := socialFixture(t, flintadminauth.MFARequired, false, true)
	for _, id := range []string{"", socialSubject, "other"} {
		client := app.FakeSocial(social.GitHub, &social.Profile{ID: id, Email: account.Email, EmailVerified: true}).
			Client.WithoutRedirects()
		start := sendAdminCookieRequest(t, client, http.MethodGet, socialStart, nil)
		sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, flintWireCookie(t, start)).AssertForbidden()
	}
	client := app.FakeSocial(social.GitHub, &social.Profile{ID: socialSubject, Token: social.Token{Access: "this-exchange"}}).
		Client.WithoutRedirects()
	start := sendAdminCookieRequest(t, client, http.MethodGet, socialStart, nil)
	app.Travel(6 * time.Minute)
	sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, flintWireCookie(t, start)).AssertForbidden()
}

func TestSocialProviderRetirement(t *testing.T) {
	t.Parallel()
	app, ctx, a, _ := socialFixture(t, flintadminauth.MFAOff, false, false)
	client := app.FakeSocial(social.GitHub, &social.Profile{ID: socialSubject}).Client.WithoutRedirects()
	begin := func() *http.Cookie {
		return flintWireCookie(t, sendAdminCookieRequest(t, client, http.MethodGet, socialStart, nil))
	}
	signed := sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, begin()).AssertRedirect("/admin")
	cookie := flintWireCookie(t, signed)
	form := url.Values{"_token": {signed.Request.Session().Token()}}
	waiting := begin()
	if err := adminauth.RetireSSOProviders(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := adminauth.SSOEpoch(ctx, "github"); err != nil {
		t.Fatal(err)
	}
	sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, waiting).AssertForbidden()
	sendAdminCookieRequest(t, client, http.MethodPost, realtimeAuthEndpoint, form, cookie).AssertForbidden()
	sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, cookie).AssertRedirect(recoveryLogin)
	if links, err := adminauth.LinkedSSO(ctx, a.ID); err != nil || len(links) != 1 {
		t.Fatal("lost social binding", err)
	}
	sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, begin()).AssertRedirect("/admin")
}

func TestExternalLoginRequiresCurrentEmail(t *testing.T) {
	for _, name := range []string{"default", "github", "github-recovery"} {
		t.Run(name, func(t *testing.T) {
			checkExternalLoginWithEmail(t, name)
		})
	}
}

func checkExternalLoginWithEmail(t *testing.T, name string) {
	t.Helper()
	key, recovery := strings.CutSuffix(name, "-recovery")
	box := make(accountRecoveryMailbox, 8)
	provider := flintadminauth.SocialProvider{Driver: social.GitHub, Label: "GitHub"}
	settings := flintadminauth.SecurityConfig{EmailVerification: flintadminauth.EmailVerificationRequired, Mail: box}
	if recovery {
		settings.MFA = flintadminauth.MFARequired
	}
	panel := flint.New(flint.Config{}, flintadminauth.Module(flintadminauth.Config{
		Providers:       []flintadminauth.SSOProvider{{Key: "default", Label: "SSO", Adapter: &testSSOProvider{mfa: true}}},
		SocialProviders: []flintadminauth.SocialProvider{provider}, Security: settings,
	}))
	app := newRealtimeSSOBrowser(t, panel, recoveryEmail)
	ctx, cancel := context.WithCancel(panelstore.WithPrefix(app.Context(), "test_realtime_sso_"))
	defer cancel()
	if err := panel.Auth().ReadySSO(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := adminauth.FindEmail(ctx, recoveryEmail)
	if err != nil {
		t.Fatal(err)
	}
	issuer, subject := stubIssuer, stubSubject
	var last string
	if recovery {
		codes := enrollSocialFactor(t, ctx, &a)
		last = lastRecoveryCode(t, ctx, a, codes)
	}
	if key == "github" {
		_, issuer = provider.Settings(ctx, "")
		subject = socialSubject
	}
	if err := adminauth.LinkSSO(ctx, adminauth.Settings{}, a, "intent", key, issuer, subject,
		func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = panel.Auth().RunMail(ctx) }()
	defer func() { cancel(); <-done }()
	client := app.FakeSocial(social.GitHub, &social.Profile{ID: socialSubject, Email: a.Email, EmailVerified: true}).
		Client.WithoutRedirects()
	start, callback := socialStart, socialReturn
	if key == "default" {
		start, callback = ssotestPath, flintadminauth.SSOCallback
	}
	guest := flintWireCookie(t, sendAdminCookieRequest(t, client, http.MethodGet, start, nil))
	if key == "default" {
		sendTestSSOBegin(t, client, guest, false)
	}
	const verify = "/admin/auth/verify-email"
	redirect := sendAdminCookieRequest(t, client, http.MethodGet, callback, nil, guest)
	target := "/admin"
	if recovery {
		pending := flintWireCookie(t, redirect.AssertRedirect(factorPath))
		page := sendAdminCookieRequest(t, client, http.MethodGet, factorPath, nil, pending).AssertOK()
		const lost = factorPath + "?recovery=1"
		if !guestDocumentData(t, page.Body).View.linksTo(lost) {
			t.Error("missing lost-phone link for social login")
		}
		redirect = (factorOwner{client: client}).post(t, pending, lost, url.Values{"action": {"confirm"}, "code": {last}})
		target = securityPath
	}
	cookie := flintWireCookie(t, redirect.AssertRedirect(verify))
	page := sendAdminCookieRequest(t, client, http.MethodGet, verify, nil, cookie).AssertOK()
	form := url.Values{"_token": {page.Request.Session().Token()}, "action": {"send"}}
	sendAdminCookieRequest(t, client, http.MethodPost, realtimeAuthEndpoint, form, cookie).AssertForbidden()
	sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, cookie).AssertRedirect(recoveryLogin)
	sendAdminCookieRequest(t, client, http.MethodPost, verify, form, cookie).AssertOK()
	msg := box.requireEvent(t, "verify_email_code")
	form.Set("action", "confirm")
	form.Set("code", strings.TrimSuffix(strings.TrimPrefix(msg.Text, "Your Flint confirmation code is "), "."))
	verified := sendAdminCookieRequest(t, client, http.MethodPost, verify, form, cookie).AssertRedirect(target)
	current := flintWireCookie(t, verified)
	if recovery {
		checkSocialReplacement(t, factorOwner{client: client}, current)
	}
	sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, current).AssertOK()
	if err := adminauth.RetireSSOProviders(ctx, nil); err != nil {
		t.Fatal(err)
	}
	sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, current).AssertRedirect(recoveryLogin)
}

func TestSocialBuiltinsRejectApplicationOverrides(t *testing.T) {
	t.Parallel()
	for _, driver := range []social.Provider{social.Google, social.GitHub, social.Microsoft} {
		panel := flint.New(flint.Config{}, flintadminauth.Module(flintadminauth.Config{
			SocialProviders: []flintadminauth.SocialProvider{{Driver: driver, Label: "Login"}},
		}))
		err := panel.Run(laravel.Options{SocialProviders: map[social.Provider]social.OAuth2{
			driver: {User: social.UserInfo("https://other.example/userinfo")},
		}})
		if err == nil || !strings.Contains(err.Error(), "distinct driver name") {
			t.Fatalf("expected %s override to fail before startup, got %v", driver, err)
		}
	}
}

func TestSocialExpiryDuringExchange(t *testing.T) {
	t.Parallel()
	client, _, _ := sessionBackend{}.socialExchangeFixture(t, false, func(app *laraveltest.Client) {
		app.Travel(5 * time.Minute)
	})
	cookie, _ := beginSocialExchange(t, client, false)
	sendAdminCookieRequest(t, client, http.MethodGet, socialReturn, nil, cookie).AssertForbidden()
}
