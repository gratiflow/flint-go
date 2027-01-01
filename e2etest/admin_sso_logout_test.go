package e2etest_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

type logoutSSOProvider struct {
	testSSOProvider
	supported bool
}

func (p *logoutSSOProvider) SupportsProviderLogout() bool { return p.supported }

func (p *logoutSSOProvider) Logout(
	_ context.Context, _ http.ResponseWriter, _ *http.Request, _ adminauth.SSOProof, remote bool,
) (string, error) {
	if remote && p.supported {
		return stubIssuer + "/logout", nil
	}
	return "", nil
}

// Exercise the shared profile and the actual logout POST with the same session.
func TestIndependentSSOLogoutMenu(t *testing.T) {
	t.Parallel()
	const (
		logout = "/admin/logout"
		remote = stubIssuer + "/logout"
	)
	for _, tc := range []struct {
		name        string
		mode        adminauth.LogoutMode
		unsupported bool
		password    bool
		choice      bool
		provider    bool
		submit      string
		target      string
	}{
		{name: "local", mode: adminauth.LogoutLocal, target: recoveryLogin},
		{name: "provider", mode: adminauth.LogoutProvider, provider: true, target: remote},
		{name: "choose local", mode: adminauth.LogoutChoice, choice: true, submit: "local", target: recoveryLogin},
		{name: "choose provider", mode: adminauth.LogoutChoice, choice: true, submit: "provider", target: remote},
		{name: "unsupported provider", mode: adminauth.LogoutProvider, unsupported: true, target: recoveryLogin},
		{name: "unsupported choice", mode: adminauth.LogoutChoice, unsupported: true, target: recoveryLogin},
		{name: "password", mode: adminauth.LogoutProvider, password: true, target: recoveryLogin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			adapter := &logoutSSOProvider{supported: !tc.unsupported}
			cfg := adminauth.Config{
				LogoutMode: tc.mode,
				Providers:  []adminauth.SSOProvider{{Key: "default", Label: "SSO", Adapter: adapter}},
			}
			if !tc.password {
				cfg.SignInMode = adminauth.SignInSSOOnly
				cfg.OwnerSSO = &adminauth.SSOIdentity{Issuer: stubIssuer, Subject: stubSubject}
			}
			panel := flint.New(flint.Config{}, adminauth.Module(cfg))
			opts := appearanceAppOptions(t, panel, "logout_sso_")
			var app *laraveltest.Client
			if tc.password {
				app = startPolicyBrowser(t, opts, false)
			} else {
				app = laraveltest.New(t, opts, laraveltest.Env(map[string]string{"APP_URL": recoveryOrigin}))
				app.Command("migrate --force").AssertSuccessful()
			}
			withConfirmationBrowser(t, app, panel, func(client *webtest.Client) {
				var login *webtest.Response
				if tc.password {
					login = policyLogin(t, client, recoveryLogin, false)
				} else {
					page := sendAdminCookieRequest(t, client, http.MethodGet, ssotestPath, nil).AssertOK()
					guest := flintWireCookie(t, page)
					sendTestSSOBegin(t, client, guest, false)
					login = sendAdminCookieRequest(t, client, http.MethodGet, adminauth.SSOCallback, nil, guest)
				}
				cookie := flintWireCookie(t, login.AssertRedirect("/admin"))
				page := sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, cookie).AssertOK().
					AssertProp("profile.logoutUrl", logout).AssertProp("profile.logoutChoice", tc.choice)
				if tc.provider {
					page.AssertProp("profile.logoutProvider", true)
				} else {
					page.AssertPropMissing("profile.logoutProvider")
				}
				form := url.Values{"_token": {page.Request.Session().Token()}}
				if tc.submit != "" {
					form.Set("mode", tc.submit)
				}
				sendAdminCookieRequest(t, client, http.MethodPost, logout, form, cookie).AssertRedirect(tc.target)
				sendAdminCookieRequest(t, client, http.MethodGet, "/admin", nil, cookie).AssertRedirect(recoveryLogin)
			})
		})
	}
}
