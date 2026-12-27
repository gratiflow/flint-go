package flint_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	audit "github.com/assurrussa/laravel-go-audit"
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
	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/resource"
)

type apiTokenUser struct {
	ID            int64
	Email         string
	Password      string
	RememberToken *string
	Admin         bool
}

func (apiTokenUser) TableName() string        { return "users" }
func (u apiTokenUser) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u apiTokenUser) AuthPassword() string   { return u.Password }
func (u apiTokenUser) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

func apiTokensClientFS(t *testing.T, pages ...string) fstest.MapFS {
	t.Helper()
	if len(pages) == 0 {
		pages = []string{
			"Flint/Root", "Flint/Error", "Flint/Dashboard", "Flint/Settings/Index",
			"Flint/Settings/Appearance", "Flint/Settings/Security", "Flint/Guest",
			"Flint/Settings/APITokens", "Flint/Settings/APITokensAdmin",
		}
	}
	encodedPages, err := json.Marshal(pages)
	if err != nil {
		t.Fatalf("marshal pages: %v", err)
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

func seedAPITokenUser(t *testing.T, ctx context.Context, email, password string, admin bool) apiTokenUser {
	t.Helper()
	var hashed string
	if password != "" {
		var err error
		hashed, err = hash.Make(ctx, password)
		if err != nil {
			t.Fatalf("hash password: %v", err)
		}
	}
	u := apiTokenUser{Email: email, Password: hashed, Admin: admin}
	if err := model.Create(ctx, &u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

func TestAPITokensValidationAndPresets(t *testing.T) {
	t.Parallel()

	preset := flint.BaseModules(
		flint.WithAPITokens[apiTokenUser](apitokens.Config{
			Scopes: []apitokens.Scope{{Key: "profile:read", Label: "Read profile"}},
		}),
		flint.WithAPITokenManagement(apitokens.ManagementConfig{
			Authorize: func(context.Context, apitokens.Action) error { return nil },
		}),
	)
	ids := moduleIDs(preset)
	if !slices.Contains(ids, "flint.api-tokens") || !slices.Contains(ids, "flint.api-tokens.admin") {
		t.Fatalf("BaseModules preset missing api token modules: %v", ids)
	}

	bootErr := func(panel *flint.Panel) error {
		_, err := laravel.New(laravel.Options{
			Env: config.NewEnv(map[string]string{
				"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
				"APP_URL": "http://127.0.0.1", "DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database",
			}),
			Packages: []laravel.Package{panel},
			Drivers:  []db.Driver{sqlite.Driver},
		})
		return err
	}

	// Empty scopes without AllowWildcard fails closed.
	p1 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.Module[apiTokenUser](apitokens.Config{}))...)
	if err := bootErr(p1); err == nil || !strings.Contains(err.Error(), "AllowWildcard") {
		t.Fatalf("expected fail-closed empty scopes error, got %v", err)
	}

	// Personal self-service module cannot be combined with adminauth.Module.
	p2 := flint.New(flint.Config{
		ClientFS: apiTokensClientFS(t),
	}, flint.Shell(
		flint.Settings(),
		adminauth.Module(),
		apitokens.Module[apiTokenUser](apitokens.Config{
			Scopes: []apitokens.Scope{{Key: "profile:read"}},
		}),
	)...)
	if err := bootErr(p2); err == nil || !strings.Contains(err.Error(), "cannot be combined with adminauth.Module") {
		t.Fatalf("expected mutual-exclusion error, got %v", err)
	}

	// AdminModule without Access and without Authorize fails closed.
	p3 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.AdminModule(apitokens.ManagementConfig{}))...)
	if err := bootErr(p3); err == nil || !strings.Contains(err.Error(), "ManagementConfig.Authorize") {
		t.Fatalf("expected missing authorization error, got %v", err)
	}

	// Unsafe SQL table name fails closed.
	p4 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.AdminModule(apitokens.ManagementConfig{
		Table:     "personal_access_tokens; DROP TABLE users",
		Authorize: func(context.Context, apitokens.Action) error { return nil },
	}))...)
	if err := bootErr(p4); err == nil || !strings.Contains(err.Error(), "invalid table name") {
		t.Fatalf("expected invalid table name error, got %v", err)
	}

	// Missing required client page fails closed.
	p5 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t, "Flint/Root", "Flint/Error", "Flint/Dashboard", "Flint/Settings/Index"),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.AdminModule(apitokens.ManagementConfig{
		Authorize: func(context.Context, apitokens.Action) error { return nil },
	}))...)
	if err := bootErr(p5); err == nil || !strings.Contains(err.Error(), "Flint/Settings/APITokensAdmin") {
		t.Fatalf("expected missing client page error, got %v", err)
	}

	// Missing flint.Settings() fails cleanly via Requires declaration.
	p6 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(apitokens.AdminModule(apitokens.ManagementConfig{
		Authorize: func(context.Context, apitokens.Action) error { return nil },
	}))...)
	if err := bootErr(p6); err == nil || !strings.Contains(err.Error(), "flint.settings") {
		t.Fatalf("expected missing settings requirement error, got %v", err)
	}

	// Excessive PruneAfterHours fails closed to prevent duration overflow.
	p7 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.AdminModule(apitokens.ManagementConfig{
		PruneAfterHours: 1 << 40,
		Authorize:       func(context.Context, apitokens.Action) error { return nil },
	}))...)
	if err := bootErr(p7); err == nil || !strings.Contains(err.Error(), "PruneAfterHours") {
		t.Fatalf("expected PruneAfterHours bounds error, got %v", err)
	}

	// AllowNoExpiry:true with custom Lifetimes (without Days:0) and omitted DefaultLifetimeDays
	// compiles cleanly and keeps a positive default lifetime instead of never-expires.
	p8 := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.Settings(), apitokens.Module[apiTokenUser](apitokens.Config{
		Scopes:        []apitokens.Scope{{Key: "profile:read"}},
		AllowNoExpiry: true,
		Lifetimes:     []apitokens.Lifetime{{Days: 7}, {Days: 30}},
	}))...)
	if err := bootErr(p8); err != nil {
		t.Fatalf("expected AllowNoExpiry with custom lifetimes to compile cleanly, got %v", err)
	}
}

func TestAPITokensSelfServiceAndBearerFlow(t *testing.T) {
	t.Parallel()

	journal := audit.New(audit.Config{
		Authorize: func(context.Context, audit.Entry) error { return nil },
	})
	admit := func(ctx context.Context, _ flint.Principal) error {
		user := auth.User[apiTokenUser](ctx)
		if user == nil || !user.Admin {
			return resource.ErrForbidden
		}
		return nil
	}
	panel := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: admit,
		Journal:   journal,
	}, flint.Shell(
		flint.Settings(),
		flint.Locale(),
		apitokens.Module[apiTokenUser](apitokens.Config{
			Scopes: []apitokens.Scope{
				{Key: "profile:read", Label: "Read profile"},
				{Key: "catalog:read", Label: "Read catalog"},
			},
			AllowWildcard: false,
			AllowNoExpiry: false,
		}),
	)...)

	migrations := append([]db.Migration{
		{Name: "2026_12_27_000001_create_users", Run: func(ctx context.Context) error {
			return schema.Create(ctx, "users", func(table *schema.Blueprint) {
				table.ID()
				table.String("email").Unique()
				table.String("password")
				table.RememberToken()
				table.Boolean("admin")
			})
		}},
		{Name: "2026_12_27_000002_create_sessions", Run: session.CreateTable},
		{Name: "2026_12_27_000003_create_tokens", Run: auth.CreateTokensTable},
	}, journal.Migrations()...)

	app := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL": "http://127.0.0.1", "DATABASE_URL": "sqlite::memory:",
			"SESSION_DRIVER": "database", "BCRYPT_ROUNDS": "4",
		}),
		Packages:   []laravel.Package{panel},
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations,
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[apiTokenUser]{})
			m.Tokens = true
			m.TokenPrefix = "flint_"
		},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Middleware(auth.Authenticate{}).Group(func(authed *routing.Router) {
					authed.Get("/me", func(r *web.Request) *web.Response {
						u := auth.User[apiTokenUser](r)
						return web.JSON(map[string]any{"email": u.Email})
					}).Middleware(auth.RequireScopes("profile:read"))
					authed.Get("/catalog", func(*web.Request) *web.Response {
						return web.JSON(map[string]bool{"ok": true})
					}).Middleware(auth.RequireScopes("catalog:read"))
				})
			},
		},
	})
	app.Command("migrate --force").AssertSuccessful()

	user := seedAPITokenUser(t, app.Context(), "staff@example.test", "secret-pass-123", true)
	ssoUser := seedAPITokenUser(t, app.Context(), "sso@example.test", "", true)

	// Passwordless host user sees canIssue=false and POST fails closed.
	ssoClient := app.ActingAs(&ssoUser).WithoutRedirects()
	ssoPage := ssoClient.Get("/admin/settings/api-tokens").AssertOK()
	ssoPage.AssertProp("apiTokens.canIssue", false)
	ssoCSRF := ssoPage.Request.Session().Token()
	ssoClient.WithHeader("X-CSRF-TOKEN", ssoCSRF).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "Blocked", "scopes": []string{"profile:read"}, "days": 30, "current": "x",
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Authenticated staff user with local password manages personal tokens.
	client := app.ActingAs(&user).WithoutRedirects()
	page := client.Get("/admin/settings/api-tokens").AssertOK()
	page.AssertInertia("Flint/Settings/APITokens")
	page.AssertProp("apiTokens.canIssue", true)
	csrf := page.Request.Session().Token()

	// Reject wrong password, unknown scope, disallowed wildcard, and disallowed no-expiry.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "CLI", "scopes": []string{"profile:read"}, "days": 30, "current": "wrong",
	}).AssertStatus(http.StatusUnprocessableEntity)
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "CLI", "scopes": []string{"admin:all"}, "days": 30, "current": "secret-pass-123",
	}).AssertStatus(http.StatusUnprocessableEntity)
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "CLI", "scopes": []string{"*"}, "wildcard": true, "days": 30, "current": "secret-pass-123",
	}).AssertStatus(http.StatusUnprocessableEntity)
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "CLI", "scopes": []string{"profile:read"}, "days": 0, "current": "secret-pass-123",
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Issue a valid scoped token.
	created := client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name": "CI Script", "scopes": []string{"profile:read"}, "days": 30, "current": "secret-pass-123",
	}).AssertStatus(http.StatusCreated)
	if cc := created.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected private no-store header, got %q", cc)
	}
	if ref := created.Header.Get("Referrer-Policy"); ref != "no-referrer" {
		t.Fatalf("expected no-referrer header, got %q", ref)
	}
	var createPayload struct {
		OK     bool   `json:"ok"`
		Token  string `json:"token"`
		Record struct {
			ID        string `json:"id"`
			RevokeURL string `json:"revokeUrl"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(created.Body), &createPayload); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if !createPayload.OK || !strings.HasPrefix(createPayload.Token, "flint_") {
		t.Fatalf("unexpected token response: %+v", createPayload)
	}

	// Plaintext token NEVER appears in subsequent Inertia page props.
	afterCreate := client.Get("/admin/settings/api-tokens").AssertOK()
	if strings.Contains(afterCreate.Body, createPayload.Token) {
		t.Fatalf("plaintext token leaked into Inertia page")
	}

	// Real Bearer API requests honor scope and revocation immediately.
	app.WithToken(createPayload.Token).Get("/api/me").AssertOK().AssertJSONPath("email", "staff@example.test")
	app.WithToken(createPayload.Token).Get("/api/catalog").AssertStatus(http.StatusForbidden)

	// Audit journal recorded creation metadata without plaintext token.
	auditPage, err := journal.List(app.Context(), audit.Filter{})
	if err != nil || len(auditPage.Entries) != 1 || auditPage.Entries[0].Kind != "api_token.created" {
		t.Fatalf("expected 1 audit entry for api_token.created, got %+v (%v)", auditPage.Entries, err)
	}
	rawAudit, err := json.Marshal(auditPage.Entries[0])
	if err != nil || strings.Contains(string(rawAudit), createPayload.Token) {
		t.Fatalf("audit entry leaked plaintext token or failed marshal: %v", err)
	}

	// Non-JSON / X-Inertia POST to token creation fails closed with 400.
	client.WithHeader("X-CSRF-TOKEN", csrf).WithHeader("X-Inertia", "true").
		PostJSON("/admin/settings/api-tokens", map[string]any{
			"name": "Inertia attempt", "scopes": []string{"profile:read"}, "days": 7, "current": "secret-pass-123",
		}).AssertStatus(http.StatusBadRequest)

	// Cross-user ownership isolation: user A cannot revoke user B's personal token.
	otherUser := seedAPITokenUser(t, app.Context(), "other@example.test", "secret-pass-123", true)
	otherTok, err := auth.CreateToken(app.Context(), &otherUser, "Other user token", auth.WithScopes("profile:read"))
	if err != nil {
		t.Fatalf("create other user token: %v", err)
	}
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(
		"/admin/settings/api-tokens/"+strconv.FormatInt(otherTok.Token.ID, 10)+"/revoke", map[string]any{},
	).AssertNotFound()
	app.WithToken(otherTok.PlainText()).Get("/api/me").AssertOK().AssertJSONPath("email", "other@example.test")

	// Revoke single token -> Bearer request immediately receives 401.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(createPayload.Record.RevokeURL, map[string]any{}).AssertOK()
	app.WithToken(createPayload.Token).Get("/api/me").AssertStatus(http.StatusUnauthorized)

	// Issue two tokens and revoke all with password confirmation.
	for _, name := range []string{"First", "Second"} {
		client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
			"name": name, "scopes": []string{"profile:read"}, "days": 7, "current": "secret-pass-123",
		}).AssertStatus(http.StatusCreated)
	}
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens/revoke-all", map[string]any{
		"current": "secret-pass-123",
	}).AssertOK().AssertJSONPath("revoked", float64(2))

	// Verify audit journal recorded created, revoked, and revoked_all events (and no-op revoke-all adds nothing).
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens/revoke-all", map[string]any{
		"current": "secret-pass-123",
	}).AssertOK().AssertJSONPath("revoked", float64(0))
	allAudit, err := journal.List(app.Context(), audit.Filter{})
	if err != nil {
		t.Fatalf("list personal audit: %v", err)
	}
	kinds := make([]string, 0, len(allAudit.Entries))
	for _, entry := range allAudit.Entries {
		kinds = append(kinds, entry.Kind)
	}
	for _, want := range []string{"api_token.created", "api_token.revoked", "api_token.revoked_all"} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("expected audit event %q, got %v", want, kinds)
		}
	}
	if len(allAudit.Entries) != 5 { // 3 created + 1 revoked + 1 revoked_all (no-op omitted)
		t.Fatalf("expected 5 personal audit entries, got %d (%v)", len(allAudit.Entries), kinds)
	}

	// When m.Tokens is disabled in Laravel, GET /settings/api-tokens renders cleanly with unavailable=true.
	disabledPanel := flint.New(flint.Config{
		ClientFS:  apiTokensClientFS(t),
		LoginURL:  "/login",
		Authorize: admit,
	}, flint.Shell(flint.Settings(), apitokens.Module[apiTokenUser](apitokens.Config{
		Scopes: []apitokens.Scope{{Key: "profile:read"}},
	}))...)
	disabledApp := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL": "http://127.0.0.1", "DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "database",
		}),
		Packages: []laravel.Package{disabledPanel},
		Drivers:  []db.Driver{sqlite.Driver},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[apiTokenUser]{})
		},
		Migrations: migrations[:2],
	})
	disabledApp.Command("migrate --force").AssertSuccessful()
	uDisabled := seedAPITokenUser(t, disabledApp.Context(), "off@example.test", "secret-pass-123", true)
	disabledApp.ActingAs(&uDisabled).Get("/admin/settings/api-tokens").AssertOK().
		AssertProp("apiTokens.unavailable", true).
		AssertProp("apiTokens.canIssue", false)
}

func TestAPITokensAdminManagementRBACAndRolePreview(t *testing.T) {
	t.Parallel()

	journal := audit.New(audit.Config{
		Authorize: func(context.Context, audit.Entry) error { return nil },
	})
	var resolveCalls atomic.Int64
	resolveOwners := func(_ context.Context, userIDs []string) (map[string]apitokens.Owner, error) {
		resolveCalls.Add(1)
		out := make(map[string]apitokens.Owner, len(userIDs))
		for _, id := range userIDs {
			out[id] = apitokens.Owner{ID: id, Label: "user-" + id + "@example.test", Email: "user-" + id + "@example.test"}
		}
		return out, nil
	}
	searchOwners := func(_ context.Context, q string) ([]string, error) {
		if strings.Contains(strings.ToLower(q), "u2@example.test") {
			return []string{"2"}, nil
		}
		return nil, nil
	}

	ownerPrincipal := flint.Principal{Namespace: "laravel", Subject: "1"}
	accessCfg := access.Config{
		Headless:        true,
		RefreshInterval: time.Hour,
		Source: &accessFixtureSource{snapshot: access.Snapshot{
			Generation: 1,
			Members:    []flint.Principal{ownerPrincipal},
			Superusers: []flint.Principal{ownerPrincipal},
			Roles: []access.Role{
				{ID: "auditor", Name: "Auditor", Permissions: []string{apitokens.View}},
			},
		}},
	}

	panel := flint.New(flint.Config{
		ClientFS: apiTokensClientFS(t),
		LoginURL: "/login",
		Journal:  journal,
	}, flint.Shell(
		flint.Settings(),
		access.Module(accessCfg),
		flint.RolePreview(),
		apitokens.AdminModule(apitokens.ManagementConfig{
			ShowInNavigation: true,
			PruneAfterHours:  24,
			ResolveOwners:    resolveOwners,
			SearchOwners:     searchOwners,
		}),
	)...)

	app := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL": "http://127.0.0.1", "DATABASE_URL": "sqlite::memory:",
			"SESSION_DRIVER": "database", "BCRYPT_ROUNDS": "4",
		}),
		Packages: []laravel.Package{panel},
		Drivers:  []db.Driver{sqlite.Driver},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[apiTokenUser]{})
			m.Tokens = true
			m.TokenPrefix = "flint_"
		},
		Migrations: append([]db.Migration{
			{Name: "2026_12_27_000001_create_users", Run: func(ctx context.Context) error {
				return schema.Create(ctx, "users", func(table *schema.Blueprint) {
					table.ID()
					table.String("email").Unique()
					table.String("password")
					table.RememberToken()
					table.Boolean("admin")
				})
			}},
			{Name: "2026_12_27_000002_create_sessions", Run: session.CreateTable},
			{Name: "2026_12_27_000003_create_tokens", Run: auth.CreateTokensTable},
		}, journal.Migrations()...),
	})
	app.Command("migrate --force").AssertSuccessful()
	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatalf("start access: %v", err)
	}
	t.Cleanup(panel.Access().Stop)
	waitForAccess(t, panel)

	u1 := seedAPITokenUser(t, app.Context(), "u1@example.test", "secret-pass-123", true)
	u2 := seedAPITokenUser(t, app.Context(), "u2@example.test", "secret-pass-123", false)

	// Issue tokens for two users: 2 active + 1 old expired (>24h ago) + 1 recently expired (1h ago).
	ctx := app.Context()
	activeTok, err := auth.CreateToken(ctx, &u1, "Deploy bot", auth.WithScopes("catalog:read"))
	if err != nil {
		t.Fatalf("create active token: %v", err)
	}
	_, err = auth.CreateToken(ctx, &u2, "Mobile app", auth.WithScopes("profile:read"))
	if err != nil {
		t.Fatalf("create u2 token: %v", err)
	}
	_, err = auth.CreateToken(ctx, &u2, "Mobile backup", auth.WithScopes("profile:read"))
	if err != nil {
		t.Fatalf("create u2 backup token: %v", err)
	}
	oldExpired, err := auth.CreateToken(ctx, &u1, "Old expired", auth.WithScopes("profile:read"), auth.ExpiresIn(-48*time.Hour))
	if err != nil {
		t.Fatalf("create old expired token: %v", err)
	}
	recentExpired, err := auth.CreateToken(ctx, &u1, "Recent expired", auth.WithScopes("profile:read"), auth.ExpiresIn(-1*time.Hour))
	if err != nil {
		t.Fatalf("create recent expired token: %v", err)
	}
	_ = oldExpired
	_ = recentExpired

	client := app.ActingAs(&u1).WithoutRedirects()
	listPage := client.Get("/admin/settings/user-api-tokens").AssertOK()
	listPage.AssertInertia("Flint/Settings/APITokensAdmin")
	listPage.AssertProp("apiTokensAdmin.total", float64(5))
	listPage.AssertProp("apiTokensAdmin.canRevoke", true)
	listPage.AssertProp("apiTokensAdmin.canPrune", true)
	if resolveCalls.Load() != 1 {
		t.Fatalf("expected 1 batched ResolveOwners call, got %d", resolveCalls.Load())
	}
	if strings.Contains(listPage.Body, activeTok.PlainText()) {
		t.Fatalf("secret token appeared in admin list")
	}

	// ShowInNavigation:true exposes User API tokens in sidebar navigation.
	if !strings.Contains(listPage.Body, `"User API tokens"`) || !strings.Contains(listPage.Body, `"icon":"key"`) {
		t.Fatalf("expected ShowInNavigation entry with key icon in navigation props")
	}

	// Filtering by status, token name, owner email (SearchOwners), and non-numeric user_id works safely.
	client.Get("/admin/settings/user-api-tokens?status=expired").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(2))
	client.Get("/admin/settings/user-api-tokens?q=Mobile").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(2))
	client.Get("/admin/settings/user-api-tokens?q=u2@example.test").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(2))
	client.Get("/admin/settings/user-api-tokens?user_id=%231").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(0))
	client.Get("/admin/settings/user-api-tokens?user_id=not-an-int").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(0))

	// Role Preview (auditor with apitokens.View only) allows read-only view and rejects mutations.
	previewRedirect := client.Get("/admin/access/preview?role=auditor").AssertStatus(http.StatusFound)
	previewBase := previewRedirect.Header.Get("Location")
	client.Get(previewBase+"/settings/user-api-tokens").AssertOK().
		AssertProp("apiTokensAdmin.canRevoke", false).
		AssertProp("apiTokensAdmin.canPrune", false)

	csrf := listPage.Request.Session().Token()
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(previewBase+"/settings/user-api-tokens/prune", map[string]any{}).
		AssertStatus(http.StatusForbidden)

	// Non-numeric owner ID on revoke-all must never coerce to user 1 or crash.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(
		"/admin/settings/user-api-tokens/owners/1abc/revoke-all", map[string]any{},
	).AssertOK().AssertJSONPath("revoked", float64(0))

	// Prune deletes ONLY the token expired > 24h ago (leaving recently expired & active intact).
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/user-api-tokens/prune", map[string]any{}).
		AssertOK().AssertJSONPath("pruned", float64(1))
	// Second no-op prune returns 0 and must not add an audit entry.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/user-api-tokens/prune", map[string]any{}).
		AssertOK().AssertJSONPath("pruned", float64(0))

	// Revoke all tokens for u2 removes both of u2's tokens.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(
		"/admin/settings/user-api-tokens/owners/"+u2.AuthIdentifier()+"/revoke-all", map[string]any{},
	).AssertOK().AssertJSONPath("revoked", float64(2))

	// Revoke single active token of u1.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(
		"/admin/settings/user-api-tokens/"+strconv.FormatInt(activeTok.Token.ID, 10)+"/revoke", map[string]any{},
	).AssertOK().AssertJSONPath("ok", true)

	// Only recentExpired remains (1 total).
	client.Get("/admin/settings/user-api-tokens").AssertOK().
		AssertProp("apiTokensAdmin.total", float64(1))

	// Verify admin audit log captured prune, revoke-owner, and single revoke (3 entries; no-op prune/revoke omitted).
	adminAudit, err := journal.List(app.Context(), audit.Filter{})
	if err != nil {
		t.Fatalf("list admin audit: %v", err)
	}
	if len(adminAudit.Entries) != 3 {
		t.Fatalf("expected 3 admin audit entries, got %d (%+v)", len(adminAudit.Entries), adminAudit.Entries)
	}
}
