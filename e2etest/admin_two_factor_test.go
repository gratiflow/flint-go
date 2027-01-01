package e2etest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	flintadminauth "github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
)

const (
	factorPrefix = "factor_owner_"
	factorPath   = "/admin/auth/factor"
	securityPath = "/admin/auth/account?section=security"
)

type factorOwner struct {
	app     *laraveltest.Client
	client  *webtest.Client
	account adminauth.Account
	codes   []string
}

func newFactorOwner(t *testing.T, settings flintadminauth.SecurityConfig) factorOwner {
	t.Helper()

	settings.MFA = flintadminauth.MFARequired
	p := flint.New(flint.Config{}, flintadminauth.Module(flintadminauth.Config{Security: settings}))
	app := laraveltest.New(t, appearanceAppOptions(t, p, factorPrefix), laraveltest.Env(map[string]string{
		"APP_URL": recoveryOrigin, "BCRYPT_ROUNDS": "4", "DATABASE_URL": "sqlite::memory:",
	}))
	app.Command("migrate --force").AssertSuccessful()
	app.Command("flint:admin:create "+recoveryEmail,
		laraveltest.Answer("Administrator password", recoveryPassword),
		laraveltest.Answer("Repeat the administrator password", recoveryPassword),
	).AssertSuccessful()
	ctx := panelstore.WithPrefix(app.Context(), factorPrefix)
	account, err := adminauth.FindEmail(ctx, recoveryEmail)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := adminauth.BeginFactor(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	secret := adminauth.NewTOTP()
	codes, err := adminauth.CompleteFactor(ctx, adminauth.Settings{MFA: adminauth.Required},
		account, proof, adminauth.FactorTOTP, secret, browserTOTP(t, secret), "")
	if err != nil {
		t.Fatal(err)
	}
	account.SecurityVersion++
	return factorOwner{app, app.Client.WithoutRedirects(), account, codes}
}

func (o factorOwner) ctx() context.Context {
	return panelstore.WithPrefix(o.app.Context(), factorPrefix)
}

func (o factorOwner) login(t *testing.T) *http.Cookie {
	t.Helper()
	page := sendAdminCookieRequest(t, o.client, http.MethodGet, recoveryLogin, nil).AssertOK()
	login := sendAdminCookieRequest(t, o.client, http.MethodPost, recoveryLogin,
		adminCredentials(page.Request.Session().Token()), flintWireCookie(t, page)).AssertRedirect(factorPath)
	return flintWireCookie(t, login)
}

func (o factorOwner) post(t *testing.T, cookie *http.Cookie, path string, form url.Values) *webtest.Response {
	t.Helper()
	page := sendAdminCookieRequest(t, o.client, http.MethodGet, path, nil, cookie).AssertOK()
	form.Set("_token", page.Request.Session().Token())
	return sendAdminCookieRequest(t, o.client, http.MethodPost, path, form, cookie)
}

func TestIndependentFactorChangeKeepsSessionOnCancel(t *testing.T) {
	t.Parallel()
	owner := newFactorOwner(t, flintadminauth.SecurityConfig{})
	signedIn := flintWireCookie(t, owner.post(t, owner.login(t), factorPath,
		url.Values{"action": {"confirm"}, "code": {owner.codes[0]}}).AssertRedirect("/admin"))
	owner.post(t, signedIn, securityPath, url.Values{
		"action": {"setup_factor"}, "current": {recoveryPassword}, "code": {owner.codes[1]},
	}).AssertRedirect(factorPath)
	active := sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	active.AssertSee("Continue setup")
	owner.post(t, signedIn, securityPath, url.Values{
		"action": {"setup_factor"}, "current": {recoveryPassword}, "code": {owner.codes[2]},
	}).AssertStatus(http.StatusUnprocessableEntity)
	owner.check(t, owner.account.SecurityVersion, 6)
	owner.post(t, signedIn, factorPath, url.Values{"action": {"cancel"}}).AssertRedirect(securityPath)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertRedirect(securityPath)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	owner.check(t, owner.account.SecurityVersion, 6)
	owner.post(t, signedIn, securityPath, url.Values{"action": {"setup_factor"}, "current": {recoveryPassword}}).
		AssertRedirect(factorPath)
	owner.app.Travel(adminauth.PendingLifetime)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertRedirect(securityPath)
	page := sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	if !slices.ContainsFunc(accountSecuritySections(t, page), func(s securityCheckSection) bool {
		return s.hasAction("setup_factor") && s.requiresCode()
	}) {
		t.Fatal("expired login still counts as a second factor")
	}
	for _, action := range []string{"setup_factor", "regenerate_codes", "disable_factor"} {
		owner.post(t, signedIn, securityPath, url.Values{"action": {action}, "current": {recoveryPassword}}).
			AssertStatus(http.StatusUnprocessableEntity)
	}
	owner.check(t, owner.account.SecurityVersion, 6)
}

func (o factorOwner) check(t *testing.T, version int64, count int) {
	t.Helper()
	if a, err := adminauth.Find(o.ctx(), o.account.ID); err != nil || a.SecurityVersion != version {
		t.Fatalf("expected security version %d: %v", version, err)
	}
	if n, err := adminauth.RemainingCodes(o.ctx(), o.account.ID); err != nil || n != count {
		t.Fatalf("remaining %d, want %d: %v", n, count, err)
	}
}

func lastRecoveryCode(t *testing.T, ctx context.Context, account adminauth.Account, codes []string) string {
	t.Helper()
	for _, code := range codes[:len(codes)-1] {
		challenge, err := adminauth.BeginFactor(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		err = adminauth.CompleteLogin(ctx, account, adminauth.Settings{MFA: adminauth.Required}, challenge, code)
		if err != nil {
			t.Fatal(err)
		}
	}
	return codes[len(codes)-1]
}

func TestIndependentLastCodeAndFactorRetry(t *testing.T) {
	t.Parallel()
	owner := newFactorOwner(t, flintadminauth.SecurityConfig{})
	last := lastRecoveryCode(t, owner.ctx(), owner.account, owner.codes)
	cookie := owner.login(t)
	const lost = factorPath + "?recovery=1"
	page := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, cookie).AssertOK()
	if !guestDocumentData(t, page.Body).View.linksTo(lost) {
		t.Fatal("missing lost-phone entry")
	}
	page = sendAdminCookieRequest(t, owner.client, http.MethodGet, lost, nil, cookie).AssertOK()
	if guestDocumentData(t, page.Body).View.linksTo("/admin/auth/recover") {
		t.Fatal("unconfigured owner recovery offered")
	}
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, cookie).AssertRedirect(recoveryLogin)
	signedIn := flintWireCookie(t, owner.post(t, cookie, lost, url.Values{"action": {"confirm"}, "code": {last}}).
		AssertRedirect(securityPath))
	owner.check(t, owner.account.SecurityVersion, 0)
	page = sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	page.AssertSee("Unused recovery codes remaining: 0.").AssertSee("No unused recovery codes remain.")
	if strings.Contains(page.Body, last) || strings.Contains(string(page.Request.Session().Encode()), last) {
		t.Fatal("retained recovery code")
	}
	for _, action := range []string{"setup_factor", "regenerate_codes"} {
		owner.post(t, signedIn, securityPath, url.Values{"action": {action}, "current": {"wrong"}}).
			AssertStatus(http.StatusUnprocessableEntity)
	}
	owner.check(t, owner.account.SecurityVersion, 0)
	owner.post(t, signedIn, securityPath, url.Values{"action": {"setup_factor"}, "current": {recoveryPassword}}).
		AssertRedirect(factorPath)
	owner.post(t, signedIn, factorPath, url.Values{"action": {"setup"}, "kind": {"totp"}}).AssertRedirect(factorPath)
	setup := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertOK()
	secret := guestDocumentData(t, setup.Body).View.Key
	if !testTOTPSecret.MatchString(secret) || strings.Contains(guestInertiaPayload(t, setup.Body), secret) {
		t.Fatal("invalid private enrollment")
	}
	for _, tc := range []struct {
		name, value string
		status      int
	}{{"Accept", "application/json", 406}, {"X-Inertia", "true", 409}} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, recoveryOrigin+factorPath, nil)
		request.Header.Set(tc.name, tc.value)
		request.AddCookie(signedIn)
		result := owner.client.Do(request).AssertStatus(tc.status)
		if strings.Contains(result.Body, secret) || strings.Contains(result.Body, "data:image/png") {
			t.Fatal("setup material exposed outside the private document")
		}
	}
	bad := owner.post(t, signedIn, factorPath, url.Values{"action": {"confirm"}, "code": {"wrong"}}).
		AssertStatus(http.StatusUnprocessableEntity)
	assertNoTOTPSetup(t, bad.Body)
	if !guestDocumentData(t, bad.Body).View.linksTo(factorPath) {
		t.Fatal("no way back to pending setup")
	}
	retry := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertOK()
	if guestDocumentData(t, retry.Body).View.Key != secret {
		t.Fatal("retry replaced the pending key")
	}
	owner.check(t, owner.account.SecurityVersion, 0)
	verified := owner.post(t, signedIn, factorPath, url.Values{"action": {"confirm"}, "code": {browserTOTP(t, secret)}}).
		AssertOK()
	owner.check(t, owner.account.SecurityVersion+1, 8)
	newCodes := guestDocumentData(t, verified.Body).View.Codes
	if len(newCodes) != 8 || strings.Contains(guestInertiaPayload(t, verified.Body), newCodes[0]) {
		t.Fatal("codes not confined to the private document")
	}
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, signedIn).AssertRedirect(recoveryLogin)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, flintWireCookie(t, verified)).AssertOK()
}

func TestIndependentFactorOwnerCanCancelRecovery(t *testing.T) {
	t.Parallel()
	const path = "/admin/auth/recover"
	settings := flintadminauth.SecurityConfig{RecoveryEmail: recoveryEmail, RecoveryToken: strings.Repeat("c4", 32)}
	owner := newFactorOwner(t, settings)
	signedIn := flintWireCookie(t, owner.post(t, owner.login(t), factorPath,
		url.Values{"action": {"confirm"}, "code": {owner.codes[0]}}).AssertRedirect("/admin"))
	sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).
		AssertOK().AssertSee("Recover administrator access")
	form := url.Values{"email": {recoveryEmail}, "token": {"invalid"}}
	owner.post(t, signedIn, path, form).AssertStatus(http.StatusUnprocessableEntity)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertRedirect(securityPath)
	form.Set("token", settings.RecoveryToken)
	owner.post(t, signedIn, path, form).AssertRedirect(factorPath)
	owner.post(t, signedIn, path, form).AssertStatus(http.StatusUnprocessableEntity)
	staged := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, signedIn).AssertOK()
	key := guestDocumentData(t, staged.Body).View.Key
	if !testTOTPSecret.MatchString(key) || strings.Contains(string(staged.Request.Session().Encode()), settings.RecoveryToken) {
		t.Fatal("invalid staged owner recovery")
	}
	owner.post(t, signedIn, factorPath, url.Values{"action": {"cancel"}}).AssertRedirect(securityPath)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	if used, err := adminauth.ConfiguredRecoveryUsed(owner.ctx(), settings); err != nil || used {
		t.Fatal("spent token on cancellation")
	}
	owner.check(t, owner.account.SecurityVersion, 7)
}

func TestIndependentFactorRecoveryWaitsForVerifiedEmail(t *testing.T) {
	t.Parallel()
	box := make(accountRecoveryMailbox, 8)
	owner := newFactorOwner(t, flintadminauth.SecurityConfig{
		EmailVerification: flintadminauth.EmailVerificationRequired, Mail: box,
	})
	const verify = "/admin/auth/verify-email"
	challenge := owner.login(t)
	submitted := owner.post(t, challenge, factorPath+"?recovery=1", url.Values{
		"action": {"confirm"}, "code": {owner.codes[0]},
	}).AssertRedirect(verify)
	pending := flintWireCookie(t, submitted)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, pending).AssertRedirect(recoveryLogin)
	owner.check(t, owner.account.SecurityVersion, 7)
	owner.post(t, pending, verify, url.Values{"action": {"send"}}).AssertOK()
	limited := owner.post(t, pending, verify, url.Values{"action": {"send"}}).AssertStatus(http.StatusTooManyRequests)
	if limited.Header.Get("Retry-After") != "" {
		t.Fatal("resending an email used the POST throttle instead of the delivery limit")
	}
	proof := pendingSocialCode(t, owner.ctx(), box, "verify_email_code")
	completed := owner.post(t, pending, verify, url.Values{"action": {"confirm"}, "code": {proof}}).AssertRedirect(securityPath)
	owner.check(t, owner.account.SecurityVersion+1, 7)
	owner.post(t, flintWireCookie(t, completed), securityPath, url.Values{
		"action": {"setup_factor"}, "current": {recoveryPassword},
	}).AssertRedirect(factorPath)
	owner.check(t, owner.account.SecurityVersion+1, 7)
}

func TestIndependentFactorRegenerationDocument(t *testing.T) {
	t.Parallel()
	owner := newFactorOwner(t, flintadminauth.SecurityConfig{})
	signedIn := flintWireCookie(t, owner.post(t, owner.login(t), factorPath,
		url.Values{"action": {"confirm"}, "code": {owner.codes[0]}}).AssertRedirect("/admin"))
	page := sendAdminCookieRequest(t, owner.client, http.MethodGet, securityPath, nil, signedIn).AssertOK()
	form := url.Values{"action": {"regenerate_codes"}, "current": {recoveryPassword}, "_token": {page.Request.Session().Token()}}
	for _, tc := range []struct {
		name, value string
		status      int
	}{{"Accept", "application/json", 406}, {"X-Inertia", "true", 400}} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, recoveryOrigin+securityPath,
			strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set(tc.name, tc.value)
		request.AddCookie(signedIn)
		owner.client.Do(request).AssertStatus(tc.status)
		owner.check(t, owner.account.SecurityVersion, 7)
	}
	completed := owner.post(t, signedIn, securityPath, form).AssertOK().AssertHeader("Referrer-Policy", "no-referrer")
	fresh := guestDocumentData(t, completed.Body).View.Codes
	if len(fresh) != 8 || strings.Contains(guestInertiaPayload(t, completed.Body), fresh[0]) {
		t.Fatal("invalid recovery document")
	}
	owner.check(t, owner.account.SecurityVersion+1, 8)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, flintWireCookie(t, completed)).
		AssertRedirect(recoveryLogin)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, signedIn).AssertRedirect(recoveryLogin)
	pending := owner.login(t)
	owner.post(t, pending, factorPath, url.Values{"action": {"confirm"}, "code": {owner.codes[1]}}).
		AssertStatus(http.StatusUnprocessableEntity)
	owner.post(t, pending, factorPath, url.Values{"action": {"confirm"}, "code": {fresh[0]}}).AssertRedirect("/admin")
	owner.check(t, owner.account.SecurityVersion+1, 7)
}

func TestIndependentOwnerTokenCommitsOnlyOnConfirmation(t *testing.T) {
	t.Parallel()
	const recoverPath = "/admin/auth/recover"
	settings := flintadminauth.SecurityConfig{RecoveryEmail: recoveryEmail, RecoveryToken: strings.Repeat("c4", 32)}
	owner := newFactorOwner(t, settings)
	pending := owner.login(t)
	page := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath+"?recovery=1", nil, pending).AssertOK()
	if !guestDocumentData(t, page.Body).View.linksTo(recoverPath) {
		t.Fatal("no configured owner recovery link")
	}
	token := url.Values{"email": {recoveryEmail}, "token": {settings.RecoveryToken}}
	start := func(cookie *http.Cookie) (*http.Cookie, string) {
		t.Helper()
		staged := flintWireCookie(t, owner.post(t, cookie, recoverPath, token).AssertRedirect(factorPath))
		page := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, staged).AssertOK()
		secret := guestDocumentData(t, page.Body).View.Key
		if !testTOTPSecret.MatchString(secret) || strings.Contains(page.Body, settings.RecoveryToken) {
			t.Fatal("invalid recovery setup")
		}
		sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, staged).AssertRedirect(recoveryLogin)
		return staged, secret
	}
	staged, _ := start(pending)
	cancelled := owner.post(t, staged, factorPath, url.Values{"action": {"cancel"}}).AssertRedirect(recoveryLogin)
	owner.check(t, owner.account.SecurityVersion, 8)
	staged, secret := start(flintWireCookie(t, cancelled))
	owner.post(t, staged, factorPath, url.Values{"action": {"confirm"}, "code": {"wrong"}}).
		AssertStatus(http.StatusUnprocessableEntity)
	if used, err := adminauth.ConfiguredRecoveryUsed(owner.ctx(), settings); err != nil || used {
		t.Fatal("spent token on failure")
	}
	owner.check(t, owner.account.SecurityVersion, 8)
	confirmed := owner.post(t, staged, factorPath, url.Values{"action": {"confirm"}, "code": {browserTOTP(t, secret)}}).AssertOK()
	if used, err := adminauth.ConfiguredRecoveryUsed(owner.ctx(), settings); err != nil || !used {
		t.Fatal("did not consume owner token")
	}
	owner.check(t, owner.account.SecurityVersion+1, 8)
	guest := flintWireCookie(t, confirmed)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, guest).AssertRedirect(recoveryLogin)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, recoverPath, nil, guest).AssertStatus(http.StatusNotFound)
	token.Set("_token", confirmed.Request.Session().Token())
	sendAdminCookieRequest(t, owner.client, http.MethodPost, recoverPath, token, guest).
		AssertStatus(http.StatusUnprocessableEntity)
	challenge := owner.login(t)
	owner.post(t, challenge, factorPath, url.Values{"action": {"confirm"}, "code": {owner.codes[0]}}).
		AssertStatus(http.StatusUnprocessableEntity)
	fresh := guestDocumentData(t, confirmed.Body).View.Codes
	owner.post(t, challenge, factorPath, url.Values{"action": {"confirm"}, "code": {fresh[0]}}).AssertRedirect("/admin")
}

func TestIndependentPasswordAndCodeLimits(t *testing.T) {
	t.Parallel()
	owner := newFactorOwner(t, flintadminauth.SecurityConfig{})
	now := time.Now().Truncate(time.Second)
	owner.app.TravelTo(now)
	for range 9 {
		sendAdminCookieRequest(t, owner.client, http.MethodGet, recoveryLogin, nil).AssertOK()
	}
	guest := sendAdminCookieRequest(t, owner.client, http.MethodGet, recoveryLogin, nil).AssertOK()
	cookie := flintWireCookie(t, guest)
	form := adminCredentials(guest.Request.Session().Token())
	form.Set("password", "wrong")
	for range 6 {
		sendAdminCookieRequest(t, owner.client, http.MethodPost, recoveryLogin, form, cookie).
			AssertStatus(http.StatusUnprocessableEntity)
	}
	pending := owner.login(t)
	for range 9 {
		sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, pending).AssertOK()
	}
	page := sendAdminCookieRequest(t, owner.client, http.MethodGet, factorPath, nil, pending).AssertOK()
	attempt := url.Values{"_token": {page.Request.Session().Token()}, "action": {"confirm"}, "code": {"wrong"}}
	for i := 1; i <= adminauth.MaxAttempts; i++ {
		rejected := sendAdminCookieRequest(t, owner.client, http.MethodPost, factorPath, attempt, pending).
			AssertStatus(http.StatusUnprocessableEntity)
		view := guestDocumentData(t, rejected.Body).View
		if i < adminauth.MaxAttempts && len(view.Forms) == 0 {
			t.Fatalf("no retry on attempt %d", i)
		}
		if i == adminauth.MaxAttempts &&
			(len(view.Forms) != 0 || !view.linksTo(recoveryLogin) || rejected.Header.Get("Retry-After") != "") {
			t.Fatal("last attempt must end the challenge and offer a fresh login")
		}
	}
	attempt.Set("code", owner.codes[0])
	// The last failure invalidated this session. CSRF rejects the stale
	// submission before it can consume another slot on the factor route.
	sendAdminCookieRequest(t, owner.client, http.MethodPost, factorPath, attempt, pending).AssertStatus(419)
	sendAdminCookieRequest(t, owner.client, http.MethodGet, "/admin", nil, pending).AssertRedirect(recoveryLogin)
	pending = owner.login(t)
	// Eight per minute replenishes one slot in 7.5s, rounded up in Retry-After.
	owner.app.TravelTo(now.Add(3 * time.Second))
	sendAdminCookieRequest(t, owner.client, http.MethodPost, recoveryLogin, form, cookie).
		AssertStatus(http.StatusTooManyRequests).AssertHeader("Retry-After", "5")
	for range 3 {
		owner.post(t, pending, factorPath, url.Values{"action": {"confirm"}, "code": {"wrong"}}).
			AssertStatus(http.StatusUnprocessableEntity)
	}
	valid := url.Values{"action": {"confirm"}, "code": {owner.codes[0]}}
	limited := owner.post(t, pending, factorPath, valid).AssertStatus(http.StatusTooManyRequests).AssertHeader("Retry-After", "5")
	limited.AssertSee("Please try again in 5 seconds.")
	if !guestDocumentData(t, limited.Body).View.linksTo(factorPath) || strings.Contains(limited.Body, owner.codes[0]) {
		t.Fatal("throttle did not return a safe verification link")
	}
	owner.check(t, owner.account.SecurityVersion, 8)
	for outcome, want := range map[string]int{"accepted": 2, "denied": 6} {
		count, err := db.Table(panelstore.Table(owner.ctx(), adminauth.AdminAudit)).
			WhereEq("action", "login_password").WhereEq("outcome", outcome).Count(owner.ctx())
		if err != nil || count != want {
			t.Fatalf("%s passwords: %d, want %d: %v", outcome, count, want, err)
		}
	}
	owner.app.TravelTo(now.Add(7500 * time.Millisecond))
	owner.post(t, pending, factorPath, valid).AssertRedirect("/admin")
	owner.check(t, owner.account.SecurityVersion, 7)
}
