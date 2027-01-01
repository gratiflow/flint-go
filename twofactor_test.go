package flint_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- RFC 6238 TOTP uses HMAC-SHA1.
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/schema"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/resource"
)

type twoFactorUser struct {
	ID            int64
	Email         string
	Password      string
	RememberToken *string
	TwoFactor     *crypt.Encrypted[auth.TwoFactorCredentials] `json:"-"`
	Admin         bool
}

func (twoFactorUser) TableName() string          { return "users" }
func (u twoFactorUser) AuthIdentifier() string   { return strconv.FormatInt(u.ID, 10) }
func (u twoFactorUser) AuthPassword() string     { return u.Password }
func (u twoFactorUser) TwoFactorAccount() string { return u.Email }
func (u twoFactorUser) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

func (u twoFactorUser) TwoFactorCredentials() *auth.TwoFactorCredentials {
	if u.TwoFactor == nil {
		return nil
	}
	return &u.TwoFactor.Value
}

func twoFactorClientFS(t *testing.T) fstest.MapFS {
	t.Helper()
	pages := []string{
		"Flint/Root", "Flint/Error", "Flint/Dashboard", "Flint/Settings/Index",
		"Flint/Settings/Appearance", "Flint/Settings/Security", "Flint/Guest",
		"Flint/Resources/Index", "Flint/Resources/Form",
	}
	encodedPages, err := json.Marshal(pages)
	if err != nil {
		t.Fatalf("marshal manifest pages: %v", err)
	}
	manifest := fmt.Sprintf(`{
		"client": "react", "contract": 9, "components": [],
		"pages": %s,
		"slots": ["flint.breadcrumbs", "flint.inbox", "flint.operations", "flint.search", "flint.sidebar",
			"flint.theme", "flint.locale", "flint.profile", "flint.settings.appearance", "flint.settings.locale",
			"flint.settings.theme"]
	}`, string(encodedPages))
	return fstest.MapFS{
		"app.js":              {Data: []byte("// stub\n")},
		"style.css":           {Data: []byte("/* stub */\n")},
		"flint-manifest.json": {Data: []byte(manifest)},
	}
}

func totpCodeForSecret(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("decode totp secret: %v", err)
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, raw)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

type parsedGuestDocument struct {
	Screen   string `json:"screen"`
	Language string `json:"language"`
	View     struct {
		Title   string   `json:"title"`
		Message string   `json:"message"`
		Info    string   `json:"info"`
		QR      string   `json:"qr"`
		Key     string   `json:"key"`
		Codes   []string `json:"codes"`
		Forms   []struct {
			Action    string `json:"action"`
			Operation string `json:"operation"`
			Submit    string `json:"submit"`
		} `json:"forms"`
		Links []struct {
			URL    string `json:"url"`
			Label  string `json:"label"`
			Button bool   `json:"button"`
		} `json:"links"`
	} `json:"view"`
}

var (
	guestDocumentPattern  = regexp.MustCompile(`<script type="application/json" id="flint-document-data">(.*?)</script>`)
	inertiaVersionPattern = regexp.MustCompile(`(?:&quot;|")version(?:&quot;|")\s*:\s*(?:&quot;|")([^"&]+)(?:&quot;|")`)
)

func extractInertiaVersion(t *testing.T, body string) string {
	t.Helper()
	match := inertiaVersionPattern.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("expected Inertia page version in response")
	}
	return match[1]
}

func parseGuestDocument(t *testing.T, body string) parsedGuestDocument {
	t.Helper()
	match := guestDocumentPattern.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("expected #flint-document-data script in HTML document, got body:\n%s", body)
	}
	var doc parsedGuestDocument
	if err := json.Unmarshal([]byte(match[1]), &doc); err != nil {
		t.Fatalf("unmarshal #flint-document-data: %v", err)
	}
	return doc
}

func newTwoFactorTestApp(t *testing.T, required bool, extraModules ...flint.Module) (*laraveltest.Client, *flint.Panel) {
	t.Helper()
	opts, panel := twoFactorOptions(t, required, extraModules...)
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()
	return app, panel
}

func twoFactorOptions(t *testing.T, required bool, extraModules ...flint.Module) (laravel.Options, *flint.Panel) {
	t.Helper()
	admit := func(ctx context.Context, _ flint.Principal) error {
		user := auth.User[twoFactorUser](ctx)
		if user == nil || !user.Admin {
			return resource.ErrForbidden
		}
		return nil
	}
	locale := flint.Locale(flint.LocaleOptions{Messages: map[string]map[string]string{
		"en": {"Two-factor authentication": "Security", "Security": "General settings"},
	}})
	cfg := flint.TwoFactorConfig{Required: required}
	if required {
		cfg.RecoveryURL = "/account/recover"
	}
	modules := append(
		flint.Shell(flint.Settings(), locale, flint.TwoFactor[twoFactorUser](cfg)),
		extraModules...,
	)
	panel := flint.New(flint.Config{
		ClientFS:  twoFactorClientFS(t),
		LoginURL:  "/login",
		Authorize: admit,
	}, modules...)

	opts := laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_NAME":       "Flint Test",
			"APP_ENV":        "testing",
			"APP_KEY":        crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL":        "http://127.0.0.1",
			"DATABASE_URL":   "sqlite::memory:",
			"SESSION_DRIVER": "database",
			"BCRYPT_ROUNDS":  "4",
		}),
		Packages: []laravel.Package{panel},
		Drivers:  []db.Driver{sqlite.Driver},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[twoFactorUser]{})
		},
		Migrations: []db.Migration{
			{Name: "2026_12_27_000001_create_users", Run: func(ctx context.Context) error {
				return schema.Create(ctx, "users", func(table *schema.Blueprint) {
					table.ID()
					table.String("email").Unique()
					table.String("password")
					table.RememberToken()
					table.Text("two_factor").Nullable()
					table.Boolean("admin")
				})
			}},
			{Name: "2026_12_27_000002_create_sessions", Run: session.CreateTable},
		},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/login", func(*web.Request) *web.Response {
				return web.HTML("login-page")
			}).Name("login")
			route.Post("/login", func(r *web.Request) *web.Response {
				var form struct {
					Email    string `json:"email"`
					Password string `json:"password"`
				}
				if err := r.BindInto(&form); err != nil {
					return web.Fail(err)
				}
				return signInWithPassword(r, form.Email, form.Password)
			})
			route.Post("/logout", func(r *web.Request) *web.Response {
				if err := auth.Logout(r); err != nil {
					return web.Fail(err)
				}
				return web.Redirect("/login")
			})
			challenge := flint.TwoFactorChallenge[twoFactorUser](panel, flint.TwoFactorChallengeOptions{
				RedirectTo:  "/admin",
				LoginURL:    "/login",
				RecoveryURL: cfg.RecoveryURL,
			})
			route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(guest *routing.Router) {
				guest.Get("/two-factor-challenge", challenge.Show).Name("two-factor.challenge")
				guest.Post("/two-factor-challenge", challenge.Submit)
			})
		}},
	}
	return opts, panel
}

func seedTwoFactorUser(t *testing.T, ctx context.Context, email, password string, admin bool) twoFactorUser {
	t.Helper()
	var hashed string
	if password != "" {
		var err error
		hashed, err = hash.Make(ctx, password)
		if err != nil {
			t.Fatalf("hash password: %v", err)
		}
	}
	u := twoFactorUser{Email: email, Password: hashed, Admin: admin}
	if err := model.Create(ctx, &u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

func TestTwoFactorConflictsWithIndependentAuthAndPresets(t *testing.T) {
	t.Parallel()

	// Preset option includes the host two-factor module.
	preset := flint.BaseModules(flint.WithTwoFactor[twoFactorUser](flint.TwoFactorConfig{Required: true}))
	if !slices.Contains(moduleIDs(preset), "flint.two-factor") {
		t.Fatalf("BaseModules(WithTwoFactor) missing flint.two-factor: %v", moduleIDs(preset))
	}

	// Combining adminauth.Module with flint.TwoFactor[U] must fail closed on startup.
	panel := flint.New(flint.Config{
		ClientFS: twoFactorClientFS(t),
	}, flint.Shell(flint.Settings(), adminauth.Module(), flint.TwoFactor[twoFactorUser]())...)

	_, err := laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": "http://127.0.0.1",
			"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database",
		}),
		Packages: []laravel.Package{panel},
		Drivers:  []db.Driver{sqlite.Driver},
	})
	if err == nil || !strings.Contains(err.Error(), "TwoFactor cannot be combined with adminauth.Module") {
		t.Fatalf("expected mutual-exclusion error, got %v", err)
	}

	// Missing required Flint/Guest page in client bundle must fail closed.
	incompleteFS := fstest.MapFS{
		"app.js":    {Data: []byte("// stub\n")},
		"style.css": {Data: []byte("/* stub */\n")},
		"flint-manifest.json": {Data: []byte(`{
			"client": "react", "contract": 9, "components": [],
			"pages": ["Flint/Root", "Flint/Error", "Flint/Dashboard", "Flint/Settings/Index", "Flint/Settings/Security"],
			"slots": ["flint.breadcrumbs", "flint.search", "flint.sidebar"]
		}`)},
	}
	missingPagePanel := flint.New(flint.Config{
		ClientFS:  incompleteFS,
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), flint.TwoFactor[twoFactorUser]())...)

	_, err = laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": "http://127.0.0.1",
			"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database",
		}),
		Packages: []laravel.Package{missingPagePanel},
		Drivers:  []db.Driver{sqlite.Driver},
	})
	if err == nil || !strings.Contains(err.Error(), "Flint/Guest") {
		t.Fatalf("expected missing Flint/Guest page error, got %v", err)
	}
}

func TestSharedSecurityPagePreservesRoutePolicies(t *testing.T) {
	const page = "Flint/Settings/Security"
	module := func(id, path string, policy func(*web.Request) error) flint.Module {
		return flint.Module{ID: id, Pages: []string{page}, Routes: []flint.Route{{
			Method: http.MethodGet, Path: path, Page: page, Authorize: policy,
			Handler: func(*web.Request) *web.Response { return web.NoContent() },
		}}}
	}
	app, _ := newTwoFactorTestApp(t, false,
		module("host.devices", "/devices", func(*web.Request) error { return nil }),
		module("host.confirm", "/confirm", func(*web.Request) error { return resource.ErrForbidden }))
	user := seedTwoFactorUser(t, app.Context(), "security@example.test", "a-strong-password", true)
	client := app.ActingAs(&user)
	client.Get("/admin/devices").AssertNoContent()
	client.Get("/admin/confirm").AssertForbidden()
}

func TestTwoFactorLifecycleAndChallenge(t *testing.T) {
	t.Parallel()

	app, _ := newTwoFactorTestApp(t, false)
	seedTwoFactorUser(t, app.Context(), "staff@example.test", "secret-pass-123", true)

	client := app.WithoutRedirects()
	loginPage := client.Get("/login").AssertOK()
	csrf := loginPage.Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {"staff@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/admin")

	// 1. Disabled settings screen exposes no secrets.
	settingsPage := client.Get("/admin/settings/two-factor").AssertOK()
	settingsPage.AssertInertia("Flint/Settings/Security")
	settingsPage.AssertProp("accountSecurity.title", "Two-factor authentication")
	settingsPage.AssertProp("localeMessages.Two-factor authentication", "Security")
	settingsPage.AssertProp("accountSecurity.sections.0.title", "Security")
	settingsPage.AssertProp("accountSecurity.activeSettingsUrl", "/admin/settings/two-factor")
	csrf = settingsPage.Request.Session().Token()

	// 2. Wrong password is rejected with 422.
	wrongPwd := client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"wrong-password"},
	})
	wrongPwd.AssertStatus(http.StatusUnprocessableEntity)
	wrongPwd.AssertProp("accountSecurity.message", "The provided password is incorrect.")
	wrongPwd.AssertProp("accountSecurityMessages.ru", "Указан неверный пароль.")

	// 3. Correct password starts setup and redirects to document-boundary setup page.
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"secret-pass-123"},
	}).AssertRedirect("/admin/settings/two-factor/setup")

	// 4. X-Inertia visit to /setup (even with matching asset version) forces full document reload via inertia.Location (409).
	inertiaVersion := extractInertiaVersion(t, settingsPage.Body)
	inertiaSetup := client.WithHeader("X-Inertia", "true").
		WithHeader("X-Inertia-Version", inertiaVersion).
		Get("/admin/settings/two-factor/setup")
	inertiaSetup.AssertStatus(http.StatusConflict)
	if loc := inertiaSetup.Header.Get("X-Inertia-Location"); loc != "/admin/settings/two-factor/setup" {
		t.Fatalf("expected X-Inertia-Location to setup path, got %q", loc)
	}

	// 5. Full document GET /setup renders private Flint/Guest with PNG QR + Base32 key (no SVG, no csrf-native.js).
	setupRes := client.Get("/admin/settings/two-factor/setup").AssertOK()
	if cc := setupRes.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected private no-store cache control, got %q", cc)
	}
	if ref := setupRes.Header.Get("Referrer-Policy"); ref != "no-referrer" {
		t.Fatalf("expected no-referrer policy, got %q", ref)
	}
	body := setupRes.Body
	if strings.Contains(body, "csrf-native.js") {
		t.Fatalf("host-auth document must not reference independent csrf-native.js")
	}
	if strings.Contains(body, "<svg") {
		t.Fatalf("setup QR must be PNG data URL, not inline SVG")
	}
	setupDoc := parseGuestDocument(t, body)
	if !strings.HasPrefix(setupDoc.View.QR, "data:image/png;base64,") {
		t.Fatalf("expected PNG data URL QR, got %q", setupDoc.View.QR)
	}
	if len(setupDoc.View.Key) < 16 {
		t.Fatalf("expected Base32 setup key, got %q", setupDoc.View.Key)
	}
	csrf = setupRes.Request.Session().Token()

	// 6. Invalid verification code returns 422 while preserving QR + key.
	badCode := client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {"000000"},
	})
	badCode.AssertStatus(http.StatusUnprocessableEntity)
	badDoc := parseGuestDocument(t, badCode.Body)
	if badDoc.View.Key != setupDoc.View.Key {
		t.Fatalf("expected setup key preserved on invalid code retry")
	}

	// 7. Valid 6-digit TOTP confirms setup and returns document-boundary recovery codes.
	validCode := totpCodeForSecret(t, setupDoc.View.Key, time.Now())
	confirmRes := client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {validCode},
	}).AssertOK()
	if ref := confirmRes.Header.Get("Referrer-Policy"); ref != "no-referrer" {
		t.Fatalf("expected no-referrer on recovery codes document, got %q", ref)
	}
	confirmDoc := parseGuestDocument(t, confirmRes.Body)
	if len(confirmDoc.View.Codes) != 8 {
		t.Fatalf("expected 8 recovery codes, got %d", len(confirmDoc.View.Codes))
	}

	// 8. Settings page shows enabled status + count, NEVER any recovery code in props.
	enabledPage := client.Get("/admin/settings/two-factor").AssertOK()
	enabledBody := enabledPage.Body
	for _, code := range confirmDoc.View.Codes {
		if strings.Contains(enabledBody, code) {
			t.Fatalf("recovery code %q leaked into Inertia settings page", code)
		}
	}
	csrf = enabledPage.Request.Session().Token()

	// 9. X-Inertia POST to view_codes is rejected fail-closed (400).
	client.WithHeader("X-Inertia", "true").Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"view_codes"}, "current": {"secret-pass-123"},
	}).AssertStatus(http.StatusBadRequest)

	// 10. Native POST view_codes renders all 8 codes at document boundary.
	viewRes := client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"view_codes"}, "current": {"secret-pass-123"},
	}).AssertOK()
	viewDoc := parseGuestDocument(t, viewRes.Body)
	if !slices.Equal(viewDoc.View.Codes, confirmDoc.View.Codes) {
		t.Fatalf("view_codes mismatch: got %v, want %v", viewDoc.View.Codes, confirmDoc.View.Codes)
	}

	// 11. Regenerate recovery codes replaces all 8 codes.
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"regenerate_codes"}, "current": {"wrong"},
	}).AssertStatus(http.StatusUnprocessableEntity)
	stillValid := client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"view_codes"}, "current": {"secret-pass-123"},
	}).AssertOK()
	if !slices.Equal(parseGuestDocument(t, stillValid.Body).View.Codes, confirmDoc.View.Codes) {
		t.Fatal("a rejected regeneration changed the saved codes")
	}
	regenRes := client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"regenerate_codes"}, "current": {"secret-pass-123"},
	}).AssertOK()
	regenDoc := parseGuestDocument(t, regenRes.Body)
	if len(regenDoc.View.Codes) != 8 || slices.Equal(regenDoc.View.Codes, confirmDoc.View.Codes) {
		t.Fatalf("expected 8 fresh recovery codes, got %v", regenDoc.View.Codes)
	}
	recoveryCode := regenDoc.View.Codes[0]

	// 12. Logout and sign in again -> redirected to branded /two-factor-challenge.
	client.Post("/logout", url.Values{"_token": {csrf}}).AssertRedirect("/login")
	loginPage = client.Get("/login").AssertOK()
	csrf = loginPage.Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {"staff@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/two-factor-challenge")

	challengePage := client.Get("/two-factor-challenge").AssertOK()
	challengeDoc := parseGuestDocument(t, challengePage.Body)
	if challengeDoc.View.Title != "Two-step verification" {
		t.Fatalf("unexpected challenge title: %q", challengeDoc.View.Title)
	}
	csrf = challengePage.Request.Session().Token()

	// Invalid challenge code returns 422.
	client.Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {confirmDoc.View.Codes[0]},
	}).AssertStatus(http.StatusUnprocessableEntity)
	client.Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {"invalid-code"},
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Valid recovery code completes challenge and logs user into /admin.
	client.Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {recoveryCode},
	}).AssertRedirect("/admin")

	// Remaining recovery codes should now be 7.
	afterChallenge := client.Get("/admin/settings/two-factor").AssertOK()
	if !strings.Contains(afterChallenge.Body, "Unused recovery codes remaining: 7.") {
		t.Fatalf("expected 7 remaining recovery codes after spending one")
	}
	csrf = afterChallenge.Request.Session().Token()

	// 13. Disable 2FA with current password succeeds when Required is false.
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"disable"}, "current": {"secret-pass-123"},
	}).AssertRedirect("/admin/settings/two-factor")

	disabledPage := client.Get("/admin/settings/two-factor").AssertOK()
	if !strings.Contains(disabledPage.Body, "Two-factor authentication is not enabled.") {
		t.Fatalf("expected disabled status after disabling 2FA")
	}
}

func TestTwoFactorRequiredGateAndSSOOnlyAndRolePreview(t *testing.T) {
	t.Parallel()

	// Non-staff user still gets 403, never redirected to 2FA setup.
	regularApp, _ := newTwoFactorTestApp(t, true)
	seedTwoFactorUser(t, regularApp.Context(), "regular@example.test", "secret-pass-123", false)
	regular := regularApp.WithoutRedirects()
	csrf := regular.Get("/login").AssertOK().Request.Session().Token()
	regular.Post("/login", url.Values{
		"_token": {csrf}, "email": {"regular@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/admin")
	regular.Get("/admin").AssertStatus(http.StatusForbidden)

	// Staff without local password sees clear guidance and POST enable fails closed.
	ssoApp, _ := newTwoFactorTestApp(t, true)
	ssoUser := seedTwoFactorUser(t, ssoApp.Context(), "sso@example.test", "", true)
	ssoClient := ssoApp.ActingAs(&ssoUser).WithoutRedirects()
	ssoPage := ssoClient.Get("/admin/settings/two-factor").AssertOK()
	if !strings.Contains(ssoPage.Body, "Set a local account password before managing two-factor authentication here.") {
		t.Fatalf("expected SSO-only password guidance")
	}
	csrf = ssoPage.Request.Session().Token()
	ssoClient.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"anything"},
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Staff user with password but no 2FA is redirected on GET and rejected with 403 on JSON/non-GET.
	staffApp, _ := newTwoFactorTestApp(t, true)
	seedTwoFactorUser(t, staffApp.Context(), "staff@example.test", "secret-pass-123", true)
	staff := staffApp.WithoutRedirects()
	csrf = staff.Get("/login").AssertOK().Request.Session().Token()
	staff.Post("/login", url.Values{
		"_token": {csrf}, "email": {"staff@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/admin")

	staff.Get("/admin").AssertRedirect("/admin/settings/two-factor")
	staff.WithHeader("X-Inertia", "true").Get("/admin").AssertStatus(http.StatusConflict)
	staff.WithHeader("Accept", "application/json").Get("/admin").AssertStatus(http.StatusForbidden)

	// Enable pending setup -> gate redirects directly to /settings/two-factor/setup.
	csrf = staff.Get("/admin/settings/two-factor").AssertOK().Request.Session().Token()
	staff.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"secret-pass-123"},
	}).AssertRedirect("/admin/settings/two-factor/setup")
	staff.Get("/admin").AssertRedirect("/admin/settings/two-factor/setup")

	// Confirm setup -> panel root opens cleanly and disabling is forbidden.
	setupRes := staff.Get("/admin/settings/two-factor/setup").AssertOK()
	setupDoc := parseGuestDocument(t, setupRes.Body)
	csrf = setupRes.Request.Session().Token()
	code := totpCodeForSecret(t, setupDoc.View.Key, time.Now())
	staff.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {code},
	}).AssertOK()

	staff.Get("/admin").AssertOK()

	settingsPage := staff.Get("/admin/settings/two-factor").AssertOK()
	csrf = settingsPage.Request.Session().Token()
	staff.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"disable"}, "current": {"secret-pass-123"},
	}).AssertStatus(http.StatusForbidden)

	// Role Preview (read-only) must block host two-factor settings and mutations.
	ownerPrincipal := flint.Principal{Namespace: "laravel", Subject: "1"}
	accessCfg := access.Config{
		Headless:        true,
		RefreshInterval: time.Hour,
		Source: &accessFixtureSource{snapshot: access.Snapshot{
			Generation: 1,
			Members:    []flint.Principal{ownerPrincipal},
			Superusers: []flint.Principal{ownerPrincipal},
			Roles: []access.Role{
				{ID: "viewer", Name: "Viewer"},
			},
		}},
	}
	roleApp, rolePanel := newTwoFactorTestApp(t, false, access.Module(accessCfg), flint.RolePreview())
	if err := rolePanel.Access().Start(roleApp.Context()); err != nil {
		t.Fatalf("start access: %v", err)
	}
	t.Cleanup(rolePanel.Access().Stop)
	waitForAccess(t, rolePanel)

	admin := seedTwoFactorUser(t, roleApp.Context(), "rp@example.test", "secret-pass-123", true)
	previewClient := roleApp.ActingAs(&admin).WithoutRedirects()
	previewRedirect := previewClient.Get("/admin/access/preview?role=viewer").AssertStatus(http.StatusFound)
	previewBase := previewRedirect.Header.Get("Location")
	previewClient.Get(previewBase + "/settings/two-factor").AssertNotFound()
	previewClient.Get(previewBase + "/settings/two-factor/setup").AssertNotFound()

	// Role Preview + Required:true must redirect unenrolled user to canonical /admin/settings/two-factor,
	// never to a 404 preview-prefixed 2FA URL.
	reqRoleApp, reqRolePanel := newTwoFactorTestApp(t, true, access.Module(accessCfg), flint.RolePreview())
	if err := reqRolePanel.Access().Start(reqRoleApp.Context()); err != nil {
		t.Fatalf("start req access: %v", err)
	}
	t.Cleanup(reqRolePanel.Access().Stop)
	waitForAccess(t, reqRolePanel)

	reqAdmin := seedTwoFactorUser(t, reqRoleApp.Context(), "req-rp@example.test", "secret-pass-123", true)
	reqPreview := reqRoleApp.ActingAs(&reqAdmin).WithoutRedirects()
	reqPreview.Get("/admin/access/preview?role=viewer").AssertRedirect("/admin/settings/two-factor")
	// Even direct access to a preview-prefixed mount URL must redirect to canonical /admin/settings/two-factor,
	// never to a 404 preview-prefixed 2FA URL.
	reqPreview.Get("/admin/access/preview/view/viewer/L2FkbWlu").AssertRedirect("/admin/settings/two-factor")
}

func TestTwoFactorReviewHardening(t *testing.T) {
	t.Parallel()

	// 1. Missing flint.Settings() fails with explicit Requires error.
	noSettingsPanel := flint.New(flint.Config{
		ClientFS:  twoFactorClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.TwoFactor[twoFactorUser]())...)
	_, err := laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL": "http://127.0.0.1", "DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database",
		}),
		Packages: []laravel.Package{noSettingsPanel},
		Drivers:  []db.Driver{sqlite.Driver},
	})
	if err == nil || !strings.Contains(err.Error(), "flint.settings") {
		t.Fatalf("expected missing settings module error, got %v", err)
	}

	// 2. Cancel setup (on /settings/two-factor and /setup), TOTP challenge login, X-Inertia challenge guards,
	//    JSON 406 on document-only actions, and Required:true allowing /locale while blocking other POSTs.
	app, _ := newTwoFactorTestApp(t, true)
	seedTwoFactorUser(t, app.Context(), "hardening@example.test", "secret-pass-123", true)
	client := app.WithoutRedirects()

	// Expired / missing challenge behavior: plain GET -> 303 /login, X-Inertia GET -> 409 Location, X-Inertia POST -> 400.
	client.Get("/two-factor-challenge").AssertRedirect("/login")
	inertiaExpired := client.WithHeader("X-Inertia", "true").Get("/two-factor-challenge").AssertStatus(http.StatusConflict)
	if loc := inertiaExpired.Header.Get("X-Inertia-Location"); loc != "/login" {
		t.Fatalf("expected X-Inertia-Location /login, got %q", loc)
	}

	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	client.WithHeader("X-Inertia", "true").Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {"000000"},
	}).AssertStatus(http.StatusBadRequest)

	// Sign in as staff without 2FA under Required:true.
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {"hardening@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/admin")

	settingsRes := client.Get("/admin/settings/two-factor").AssertOK()
	csrf = settingsRes.Request.Session().Token()

	// Required:true allows header locale switching while still blocking unrelated POSTs.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/locale", map[string]string{
		"locale": "ru",
	}).AssertOK()

	// Start setup, verify Continue setup button redirects to /setup (compatible with older clients without section.links),
	// verify Accept: application/json is rejected (406) on document-only setup screen, then cancel setup.
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"secret-pass-123"},
	}).AssertRedirect("/admin/settings/two-factor/setup")
	pendingSettings := client.Get("/admin/settings/two-factor").AssertOK()
	csrf = pendingSettings.Request.Session().Token()
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"continue"},
	}).AssertRedirect("/admin/settings/two-factor/setup")
	client.WithHeader("Accept", "application/json").Get("/admin/settings/two-factor/setup").AssertStatus(http.StatusNotAcceptable)

	setupPage := client.Get("/admin/settings/two-factor/setup").AssertOK()
	csrf = setupPage.Request.Session().Token()
	client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"cancel"},
	}).AssertRedirect("/admin/settings/two-factor")
	client.Get("/admin/settings/two-factor/setup").AssertRedirect("/admin/settings/two-factor")

	// Re-enable, submit empty code (422 without burning confirm), then confirm with real TOTP.
	csrf = client.Get("/admin/settings/two-factor").AssertOK().Request.Session().Token()
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {"secret-pass-123"},
	}).AssertRedirect("/admin/settings/two-factor/setup")

	setupPage = client.Get("/admin/settings/two-factor/setup").AssertOK()
	doc := parseGuestDocument(t, setupPage.Body)
	csrf = setupPage.Request.Session().Token()
	client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {"   "},
	}).AssertStatus(http.StatusUnprocessableEntity)

	totpNow := totpCodeForSecret(t, doc.View.Key, time.Now())
	client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {csrf}, "action": {"confirm"}, "code": {totpNow},
	}).AssertOK()

	// Cancel action must NEVER disable an already-confirmed 2FA enrollment.
	csrf = client.Get("/admin/settings/two-factor").AssertOK().Request.Session().Token()
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"cancel"},
	}).AssertRedirect("/admin/settings/two-factor")
	client.Get("/admin").AssertOK()

	// Log out and sign in using a 6-digit TOTP code on /two-factor-challenge (not just recovery code).
	client.Post("/logout", url.Values{"_token": {csrf}}).AssertRedirect("/login")
	csrf = client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {"hardening@example.test"}, "password": {"secret-pass-123"},
	}).AssertRedirect("/two-factor-challenge")

	chPage := client.Get("/two-factor-challenge").AssertOK()
	csrf = chPage.Request.Session().Token()
	// X-Inertia POST on active challenge must fail with 400 before consuming challenge.
	client.WithHeader("X-Inertia", "true").Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {totpNow},
	}).AssertStatus(http.StatusBadRequest)

	// Valid next-step TOTP completes challenge and admits to /admin (prevents same-step replay).
	client.Post("/two-factor-challenge", url.Values{
		"_token": {csrf}, "code": {totpCodeForSecret(t, doc.View.Key, time.Now().Add(30*time.Second))},
	}).AssertRedirect("/admin")
	client.Get("/admin").AssertOK()
}
