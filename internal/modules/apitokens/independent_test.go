//nolint:testpackage // Exercise storage, session confirmation and revocation as one lifecycle.
package apitokens

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbacsql"
	"github.com/gratiflow/flint-go/resource"
)

const (
	tokenTestPrefix   = "staff_"
	tokenTestPassword = "local-admin-password"
	tokenTestScope    = "catalog:read"
)

func tokenFixture(t *testing.T) (*laraveltest.Client, context.Context, independentOwner, *web.Request) {
	t.Helper()
	module := NewIndependent(Config{Scopes: []Scope{{Key: tokenTestScope}}})
	migrations := slices.Concat(adminauth.Migrations(), rbacsql.AdminSetupMigrations(), module.Migrations)
	for i, migration := range migrations {
		migrations[i].Run = func(ctx context.Context) error {
			return migration.Run(panelstore.WithPrefix(ctx, tokenTestPrefix))
		}
	}
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Migrations: migrations,
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "BCRYPT_ROUNDS": "4"}))
	app.Command("migrate --force").AssertSuccessful()
	ctx := panelstore.WithPrefix(app.Context(), tokenTestPrefix)
	if err := migrateAdminTokens(ctx); err != nil {
		t.Fatal(err)
	}
	hashed, err := hash.Make(ctx, tokenTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	id, err := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).InsertGetID(ctx, db.Values{
		"email": "staff@example.test", "password_hash": hashed, "display_name": "Example Staff",
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := adminauth.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	owner := independentOwner{account: account}
	actor := panel.Principal{Namespace: panel.AdminNamespace, Subject: owner.subject()}
	ctx = panel.WithPrincipal(ctx, actor)
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodPost, PersonalPath, nil)).WithContext(ctx)
	r.SetSession(session.New(session.NewID(), nil))
	r.Session().Put(adminauth.SessionVersionKey, account.SecurityVersion)
	r.Session().Put(session.UserIDKey, actor.Subject)
	return app, ctx, owner, r
}

func tokenVerifier() AdminVerifier {
	return AdminVerifier{
		TablePrefix: tokenTestPrefix, Scopes: []Scope{{Key: tokenTestScope}},
		Authorize: func(ctx context.Context, p panel.Principal) error {
			if actor, ok := panel.PrincipalFrom(ctx); !ok || actor != p || actor.Namespace != panel.AdminNamespace {
				return resource.ErrForbidden
			}
			return nil
		},
	}
}

func issueToken(t *testing.T, ctx context.Context, owner independentOwner) (auth.PersonalAccessToken, string) {
	t.Helper()
	record, raw, err := owner.issue(ctx, "Reader", []string{tokenTestScope, "archive:read"}, time.Hour)
	if err != nil || raw == "" || record.ID < 1 {
		t.Fatalf("issue credentials: %v", err)
	}
	return record, raw
}

func rejectToken(t *testing.T, ctx context.Context, raw string, v AdminVerifier) {
	t.Helper()
	p, scopes, err := VerifyAdminToken(ctx, raw, v)
	if err == nil || p.Valid() || scopes != nil {
		t.Fatal("rejected credentials returned an identity or scopes")
	}
}

func TestIndependentTokenLifecycle(t *testing.T) {
	app, ctx, owner, _ := tokenFixture(t)
	record, raw := issueToken(t, ctx, owner)
	v := tokenVerifier()
	_, secret, _ := strings.Cut(raw, ".")
	stored, err := adminTokens(ctx).WhereEq("id", record.ID).First[adminTokenRow](ctx)
	if err != nil || stored.Digest != adminDigest(secret) || strings.Contains(stored.Digest, secret) {
		t.Fatalf("expected only the digest to persist: %v", err)
	}
	for _, malformed := range []string{"", "1|host", raw + "x", raw[:len(raw)-1] + "!", strings.Replace(raw, "_1.", "_01.", 1)} {
		rejectToken(t, ctx, malformed, v)
	}
	inactive := v
	inactive.Authorize = nil
	rejectToken(t, ctx, raw, inactive)
	inactive = v
	inactive.Scopes = []Scope{{Key: "other"}}
	rejectToken(t, ctx, raw, inactive)
	inactive = v
	inactive.Security.MFA = adminauth.Required
	rejectToken(t, ctx, raw, inactive)
	inactive = v
	inactive.Security.EmailVerification = adminauth.EmailRequired
	rejectToken(t, ctx, raw, inactive)

	for range 2 {
		actor, scopes, err := VerifyAdminToken(app.Context(), raw, v)
		if err != nil || actor.Namespace != panel.AdminNamespace || actor.Subject != owner.subject() ||
			!slices.Equal(scopes, []string{tokenTestScope}) {
			t.Fatalf("expected current identity and narrowed scopes: %v", err)
		}
	}
	v.Authorize = func(context.Context, panel.Principal) error { return resource.ErrForbidden }
	rejectToken(t, ctx, raw, v)
	list, err := owner.tokens(ctx)
	if err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Fatalf("missing list metadata: %v", err)
	}
	encoded, err := json.Marshal(list)
	if err != nil || strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), stored.Digest) {
		t.Fatal("list exposed credential material")
	}
	app.TravelTo(*record.ExpiresAt)
	rejectToken(t, ctx, raw, tokenVerifier())
}

func TestIndependentTokenAccountRecoveryAndRevocation(t *testing.T) {
	_, ctx, owner, r := tokenFixture(t)
	record, raw := issueToken(t, ctx, owner)
	other := owner
	other.account.ID++
	if _, err := other.revoke(ctx, record.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("cross-account revocation: %v", err)
	}
	if count, err := other.revokeAll(ctx); err != nil || count != 0 {
		t.Fatalf("cross-account bulk revocation: %v", err)
	}
	if _, _, err := VerifyAdminToken(ctx, raw, tokenVerifier()); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.revoke(ctx, record.ID); err != nil {
		t.Fatal(err)
	}
	rejectToken(t, ctx, raw, tokenVerifier())
	_, raw = issueToken(t, ctx, owner)
	update := func(values db.Values) {
		t.Helper()
		q := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).WhereEq("id", owner.account.ID)
		if _, err := q.Update(ctx, values); err != nil {
			t.Fatal(err)
		}
	}
	update(db.Values{"deleted_at": date.Now(ctx)})
	rejectToken(t, ctx, raw, tokenVerifier())
	update(db.Values{"deleted_at": nil, versionColumn: owner.account.SecurityVersion + 1})
	rejectToken(t, ctx, raw, tokenVerifier())
	if _, err := (HostHooks{}).independentAccount(r); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatal("stale browser session admitted after recovery")
	}
	if err := owner.withConfirmation(r, confirmation{Current: tokenTestPassword}, func(context.Context) error {
		t.Fatal("stale confirmation performed a mutation")
		return nil
	}); err == nil {
		t.Fatal("stale account confirmation accepted")
	}
}

func TestIndependentConfirmation(t *testing.T) {
	app, ctx, owner, r := tokenFixture(t)
	if _, err := (HostHooks{}).independentAccount(r); err != nil {
		t.Fatal(err)
	}
	host := r.WithContext(panel.WithPrincipal(ctx, panel.Principal{Namespace: panel.LaravelNamespace, Subject: owner.subject()}))
	if _, err := (HostHooks{}).independentAccount(host); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatal("host user accepted as an administrator")
	}
	applied := 0
	apply := func(tx context.Context) error {
		if !db.InTransaction(tx) {
			t.Fatal("confirmation must wrap mutation in an account transaction")
		}
		applied++
		return nil
	}
	if err := owner.withConfirmation(r, confirmation{Current: "invalid"}, apply); err == nil || applied != 0 {
		t.Fatal("bad password accepted")
	}
	if err := owner.withConfirmation(r, confirmation{Current: tokenTestPassword}, apply); err != nil || applied != 1 {
		t.Fatalf("local password confirmation: %v", err)
	}
	owner.security.MFA = adminauth.Required
	if err := owner.withConfirmation(r, confirmation{Current: tokenTestPassword}, apply); err == nil || applied != 1 {
		t.Fatal("required MFA bypassed")
	}
	owner.useSSO = true
	r.Session().Put(adminauth.SSOSessionKey, map[string]any{"Provider": "example"})
	screen := personalScreenView{}
	if err := owner.configure(r, &screen); err != nil || screen.CanIssue || screen.SSOReauthURL == "" {
		t.Fatalf("SSO reauthentication must be offered: %v", err)
	}
	if err := owner.withConfirmation(r, confirmation{Current: tokenTestPassword}, apply); err == nil || applied != 1 {
		t.Fatal("password substituted for fresh SSO")
	}
	r.Session().Put(adminauth.SSOFreshAtKey, date.Now(ctx).Unix())
	if err := owner.withConfirmation(r, confirmation{}, apply); err != nil || applied != 2 {
		t.Fatalf("fresh SSO confirmation: %v", err)
	}
	app.Travel(adminauth.SSOOnlyFreshWindow + time.Second)
	if err := owner.withConfirmation(r, confirmation{}, apply); err == nil || applied != 2 {
		t.Fatal("expired SSO accepted")
	}
}

func TestIndependentManagement(t *testing.T) {
	app, ctx, owner, _ := tokenFixture(t)
	record, raw := issueToken(t, ctx, owner)
	admin := adminHandler{independent: true, hooks: HostHooks{HasAccess: true, Can: func(_ context.Context, permission string) bool {
		return permission == View || permission == Revoke || permission == Prune
	}}}
	for _, action := range []Action{ActionView, ActionRevoke, ActionPrune} {
		if admin.canAction(ctx, action) {
			t.Fatalf("Laravel token permission granted %s on administrator tokens", action)
		}
	}
	for _, query := range []string{"reader", "example.test", "Example Staff", owner.subject()} {
		filter := ListFilter{Query: query, Status: statusActive, UserID: owner.subject()}
		page, owners, err := listAdminTokens(ctx, date.Now(ctx), filter)
		if err != nil || len(page.Rows) != 1 || page.Rows[0].ID != record.ID || owners[owner.subject()].Email != owner.account.Email {
			t.Fatalf("administrator management query %q: %v", query, err)
		}
	}
	if _, ok, err := admin.deleteToken(ctx, record.ID); err != nil || !ok {
		t.Fatalf("manager revocation: %v", err)
	}
	rejectToken(t, ctx, raw, tokenVerifier())
	_, raw = issueToken(t, ctx, owner)
	if n, err := admin.deleteOwnerTokens(ctx, strconv.FormatInt(owner.account.ID, 10)); err != nil || n != 1 {
		t.Fatalf("manager revoked %d tokens: %v", n, err)
	}
	rejectToken(t, ctx, raw, tokenVerifier())
	record, _ = issueToken(t, ctx, owner)
	app.TravelTo(*record.ExpiresAt)
	if n, err := admin.pruneTokens(ctx, date.Now(ctx)); err != nil || n != 0 {
		t.Fatal("prune included the cutoff")
	}
	if n, err := admin.pruneTokens(ctx, date.Now(ctx).Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("prune expired: %v", err)
	}
}

func TestIndependentModuleRejectsAmbiguousConfig(t *testing.T) {
	base := Config{Scopes: []Scope{{Key: tokenTestScope}}}
	for _, cfg := range []Config{
		{},
		{Scopes: base.Scopes, AllowWildcard: true},
		{Scopes: base.Scopes, AllowNoExpiry: true},
		{Scopes: base.Scopes, Management: &ManagementConfig{Table: "personal_access_tokens"}},
		{Scopes: base.Scopes, Management: &ManagementConfig{}},
	} {
		mod := NewIndependent(cfg)
		feature, ok := panelweb.ModuleFeature(mod).(Feature)
		if !ok {
			t.Fatal("missing module configuration")
		}
		if _, err := feature.Bind(mod, HostHooks{}); err == nil {
			t.Fatal("invalid configuration compiled")
		}
	}
}

func TestIndependentPersonalHTTP(t *testing.T) {
	_, ctx, _, browser := tokenFixture(t)
	cfg, err := normalizeConfig(Config{Scopes: []Scope{{Key: tokenTestScope}}})
	if err != nil {
		t.Fatal(err)
	}
	handler := personalHandler{cfg: cfg, currentUser: HostHooks{}.independentAccount}
	request := func(body string) *web.Request {
		httpRequest := httptest.NewRequestWithContext(ctx, http.MethodPost, PersonalPath, strings.NewReader(body))
		httpRequest.Header.Set("Accept", "application/json")
		httpRequest.Header.Set("Content-Type", "application/json")
		r := web.NewRequest(httpRequest).WithContext(ctx)
		r.SetSession(browser.Session())
		return r
	}
	const input = `{"name":"reader","days":7,"scopes":["catalog:read"],"current":"local-admin-password"}`
	for _, bad := range []string{
		strings.Replace(input, "catalog:read", "*", 1),
		strings.Replace(input, "catalog:read", "unknown", 1),
		strings.Replace(input, tokenTestPassword, "invalid", 1),
		strings.Replace(input, `"days":7`, `"days":0`, 1),
	} {
		if res := handler.create(request(bad)); res.Status != http.StatusUnprocessableEntity {
			t.Fatalf("invalid request returned %d", res.Status)
		}
	}
	inertia := request(input)
	inertia.Header.Set("X-Inertia", "true")
	if res := handler.create(inertia); res.Status != http.StatusBadRequest {
		t.Fatal("Inertia may not receive a secret")
	}
	res := handler.create(request(input))
	var created struct {
		Token  string            `json:"token"`
		Record personalTokenView `json:"record"`
	}
	if res.Status != http.StatusCreated || json.Unmarshal(res.Body, &created) != nil || created.Token == "" ||
		created.Record.ID != "1" || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("expected one no-store issuance: HTTP %d", res.Status)
	}
	if failed := handler.revokeAll(request(`{"current":"wrong"}`)); failed.Status != http.StatusUnprocessableEntity {
		t.Fatalf("wrong password on revoke-all returned %d", failed.Status)
	}
	if _, _, err := VerifyAdminToken(ctx, created.Token, tokenVerifier()); err != nil {
		t.Fatal(err)
	}
	if revoked := handler.revokeAll(request(`{"current":"local-admin-password"}`)); revoked.Status != http.StatusOK {
		t.Fatalf("revoke-all returned %d", revoked.Status)
	}
	rejectToken(t, ctx, created.Token, tokenVerifier())
}

func TestIndependentTokenRevokedDuringAdmission(t *testing.T) {
	_, ctx, owner, _ := tokenFixture(t)
	record, raw := issueToken(t, ctx, owner)
	v := tokenVerifier()
	v.Authorize = func(c context.Context, _ panel.Principal) error {
		_, err := owner.revoke(c, record.ID)
		return err
	}
	p, scopes, err := VerifyAdminToken(ctx, raw, v)
	if !errors.Is(err, auth.ErrUnauthenticated) || p.Valid() || scopes != nil {
		t.Fatal("revocation during admission failed to invalidate the credential")
	}
}

func TestSocialSessionCannotConfirmAdministratorToken(t *testing.T) {
	_, ctx, owner, r := tokenFixture(t)
	owner.useSSO = true
	r.Session().Put(adminauth.SSOSessionKey, map[string]any{"Provider": "social", "Social": true})
	r.Session().Put(adminauth.SSOFreshAtKey, date.Now(ctx).Unix())
	screen := personalScreenView{}
	if err := owner.configure(r, &screen); err != nil || screen.CanIssue || screen.SSOReauthURL != "" ||
		screen.FreshSSO || screen.UnavailableReason != noSSOText {
		t.Fatalf("unsupported social confirmation was offered: %v", err)
	}
	if err := owner.withConfirmation(r, confirmation{}, func(context.Context) error {
		t.Fatal("social session authorized privileged token operation")
		return nil
	}); err == nil {
		t.Fatal("social session reported a successful confirmation")
	}
}
