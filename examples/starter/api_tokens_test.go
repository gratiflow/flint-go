package main_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
	"github.com/gratiflow/flint-go/examples/starter/models"
)

const sellersAPI = "/api/catalog/sellers"

func TestStarterHostAPITokensAndDemoAPI(t *testing.T) {
	t.Parallel()
	env := databaseEnv(t, "memory").With(map[string]string{
		"FLINT_INDEPENDENT_AUTH": "false",
	})
	app := laraveltest.New(t, bootstrap.Options(env))
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()

	client := app.WithoutRedirects()
	csrf := client.Get("/login").AssertOK().Request.Session().Token()
	client.Post("/login", url.Values{
		"_token": {csrf}, "email": {seeders.DemoEmail}, "password": {seeders.DemoPassword},
	}).AssertRedirect("/")

	// 1. Open Settings -> API tokens in host mode and verify fail-closed default lifetime (30d, not 0).
	page := client.Get("/admin/settings/api-tokens").AssertOK()
	page.AssertInertia("Flint/Settings/APITokens")
	page.AssertProp("apiTokens.canIssue", true)
	page.AssertProp("apiTokens.defaultLifetimeDays", float64(30))
	csrf = page.Request.Session().Token()

	profileRes := client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name":    "Profile reader",
		"scopes":  []string{"profile:read"},
		"days":    30,
		"current": seeders.DemoPassword,
	}).AssertStatus(http.StatusCreated)
	var issued struct {
		Token  string `json:"token"`
		Record struct {
			ID        string `json:"id"`
			RevokeURL string `json:"revokeUrl"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(profileRes.Body), &issued); err != nil {
		t.Fatalf("unmarshal issued token: %v", err)
	}
	if !strings.HasPrefix(issued.Token, "flint_") {
		t.Fatalf("expected flint_ token prefix, got %q", issued.Token)
	}

	// 2. Bearer token accesses /api/me, rejected on /api/products (403 insufficient scope).
	app.WithToken(issued.Token).Get("/api/me").AssertOK().
		AssertJSONPath("user.email", seeders.DemoEmail).
		AssertJSONPath("token.name", "Profile reader")
	app.WithToken(issued.Token).Get("/api/products").AssertStatus(http.StatusForbidden)
	client.Get(sellersAPI).AssertStatus(http.StatusUnauthorized)
	app.WithToken(issued.Token).Get(sellersAPI).AssertStatus(http.StatusForbidden)

	// 3. Issue a catalog token and exercise /api/categories, /api/products, and POST /api/products.
	catalogRes := client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON("/admin/settings/api-tokens", map[string]any{
		"name":    "Catalog sync",
		"scopes":  []string{"catalog:read", "catalog:write"},
		"days":    7,
		"current": seeders.DemoPassword,
	}).AssertStatus(http.StatusCreated)
	var catalogIssued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(catalogRes.Body), &catalogIssued); err != nil {
		t.Fatalf("unmarshal catalog token: %v", err)
	}

	app.WithToken(catalogIssued.Token).Get("/api/categories").AssertOK()
	app.WithToken(catalogIssued.Token).Get(sellersAPI).AssertOK()
	app.WithToken(catalogIssued.Token).Get("/api/products").AssertOK()

	sellerID, err := db.SelectOne[int64](app.Context(), "SELECT id FROM demo_sellers ORDER BY id LIMIT 1")
	if err != nil || sellerID <= 0 {
		t.Fatalf("load demo seller id: %d, %v", sellerID, err)
	}
	app.WithToken(catalogIssued.Token).PostJSON("/api/products", map[string]any{
		"name":        "API Desk Lamp",
		"nameEnglish": "API Desk Lamp",
		"sku":         "  ",
		"price":       4900,
		"sellerId":    sellerID,
	}).AssertStatus(http.StatusCreated).AssertJSONPath("data.name", "API Desk Lamp")

	// Duplicate product name returns 422 (never 500), and second blank-SKU product succeeds cleanly.
	app.WithToken(catalogIssued.Token).PostJSON("/api/products", map[string]any{
		"name":     "API Desk Lamp",
		"price":    4900,
		"sellerId": sellerID,
	}).AssertStatus(http.StatusUnprocessableEntity)
	app.WithToken(catalogIssued.Token).PostJSON("/api/products", map[string]any{
		"name":     "API Floor Lamp",
		"sku":      "",
		"price":    5900,
		"sellerId": sellerID,
	}).AssertStatus(http.StatusCreated)

	// 4. Inspect tokens in User API tokens, including owner email search via SearchOwners.
	adminPage := client.Get("/admin/settings/user-api-tokens?q=" + url.QueryEscape(seeders.DemoEmail)).AssertOK()
	adminPage.AssertInertia("Flint/Settings/APITokensAdmin")
	adminPage.AssertProp("apiTokensAdmin.total", float64(2))
	if !strings.Contains(adminPage.Body, seeders.DemoEmail) {
		t.Fatalf("expected resolved owner email %q in admin token view", seeders.DemoEmail)
	}

	// Non-admin host user: can mint profile:read (defaulting to 30d expiry when days omitted),
	// cannot mint catalog scopes, and cannot call /api/products even with a pre-created token.
	hashed, err := hash.Make(app.Context(), "regular-pass-123")
	if err != nil {
		t.Fatalf("hash regular user password: %v", err)
	}
	regularUser := models.User{Email: "regular-api@example.test", Password: hashed, TeamID: 1, Admin: false}
	if err := model.Create(app.Context(), &regularUser); err != nil {
		t.Fatalf("create regular user: %v", err)
	}
	app.PostJSON("/api/tokens", map[string]any{
		"email": regularUser.Email, "password": "regular-pass-123",
		"name": "Regular catalog attempt", "scopes": []string{"catalog:write"},
	}).AssertStatus(http.StatusForbidden)
	regRes := app.PostJSON("/api/tokens", map[string]any{
		"email": regularUser.Email, "password": "regular-pass-123", "name": "Regular profile",
	}).AssertStatus(http.StatusCreated)
	var regIssued struct {
		Token  string                   `json:"token"`
		Record auth.PersonalAccessToken `json:"record"`
	}
	if err := json.Unmarshal([]byte(regRes.Body), &regIssued); err != nil {
		t.Fatalf("unmarshal regular token: %v", err)
	}
	if regIssued.Record.ExpiresAt == nil {
		t.Fatalf("expected omitted days on POST /api/tokens to default to 30 days, got nil expires_at")
	}
	app.WithToken(regIssued.Token).Get("/api/me").AssertOK().AssertJSONPath("user.email", regularUser.Email)

	forcedCatTok, err := auth.CreateToken(
		app.Context(), &regularUser, "Forced cat", auth.WithScopes("catalog:read", "catalog:write"),
	)
	if err != nil {
		t.Fatalf("create forced regular catalog token: %v", err)
	}
	app.WithToken(forcedCatTok.PlainText()).Get(sellersAPI).AssertStatus(http.StatusForbidden)
	app.WithToken(forcedCatTok.PlainText()).Get("/api/products").AssertStatus(http.StatusForbidden)
	app.WithToken(forcedCatTok.PlainText()).PostJSON("/api/products", map[string]any{
		"name": "Unauthorized product", "price": 100, "sellerId": sellerID,
	}).AssertStatus(http.StatusForbidden)

	// 5. Revoke profile token via Flint UI -> /api/me immediately returns 401.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(issued.Record.RevokeURL, map[string]any{}).AssertOK()
	app.WithToken(issued.Token).Get("/api/me").AssertStatus(http.StatusUnauthorized)

	// 6. Revoke current catalog token via DELETE /api/tokens/current -> /api/products returns 401.
	app.WithToken(catalogIssued.Token).Delete("/api/tokens/current").AssertStatus(http.StatusNoContent)
	app.WithToken(catalogIssued.Token).Get("/api/products").AssertStatus(http.StatusUnauthorized)
	app.WithToken(catalogIssued.Token).Get(sellersAPI).AssertStatus(http.StatusUnauthorized)

	// 7. POST /api/tokens enforces 2FA challenge when user has confirmed TOTP.
	client.Post("/admin/settings/two-factor", url.Values{
		"_token": {csrf}, "action": {"enable"}, "current": {seeders.DemoPassword},
	}).AssertRedirect("/admin/settings/two-factor/setup")
	setupRes := client.Get("/admin/settings/two-factor/setup").AssertOK()
	match := starterGuestDocRE.FindStringSubmatch(setupRes.Body)
	if len(match) != 2 {
		t.Fatalf("missing setup document JSON")
	}
	var setupDoc struct {
		View struct {
			Key string `json:"key"`
		} `json:"view"`
	}
	if err := json.Unmarshal([]byte(match[1]), &setupDoc); err != nil {
		t.Fatalf("unmarshal setup doc: %v", err)
	}
	setupCSRF := setupRes.Request.Session().Token()
	client.Post("/admin/settings/two-factor/setup", url.Values{
		"_token": {setupCSRF}, "action": {"confirm"}, "code": {starterTOTP(t, setupDoc.View.Key, time.Now())},
	}).AssertOK()

	tfPrompt := app.PostJSON("/api/tokens", map[string]any{
		"email": seeders.DemoEmail, "password": seeders.DemoPassword, "name": "2FA CLI",
	}).AssertOK()
	tfPrompt.AssertJSONPath("two_factor", true)
	if !strings.Contains(tfPrompt.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("expected private, no-store on two_factor prompt, got %q", tfPrompt.Header.Get("Cache-Control"))
	}
	app.PostJSON("/api/tokens", map[string]any{
		"email": seeders.DemoEmail, "password": seeders.DemoPassword, "name": "2FA CLI", "code": "000000",
	}).AssertStatus(http.StatusUnprocessableEntity)
	app.PostJSON("/api/tokens", map[string]any{
		"email": seeders.DemoEmail, "password": seeders.DemoPassword, "name": "2FA CLI",
		"code": starterTOTP(t, setupDoc.View.Key, time.Now().Add(30*time.Second)),
	}).AssertStatus(http.StatusCreated)
}

func TestStarterIndependentAPITokensAndDemoAPI(t *testing.T) {
	t.Parallel()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "starter-api-tokens.sqlite")
	env := config.NewEnv(map[string]string{
		"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": "http://127.0.0.1",
		"BCRYPT_ROUNDS": "4", "DATABASE_URL": dsn, "SESSION_DRIVER": "cookie",
		"FLINT_INDEPENDENT_AUTH": "true", "FLINT_ACCESS": "true",
		"FLINT_DEMO_API_TOKENS": "true",
		allowWildcard:           "true", allowNoExpiry: "true",
	})
	options, panel := bootstrap.Build(env, bootstrap.DemoVideo{})
	setup := laraveltest.New(t, options)
	setup.Command("migrate --force").AssertSuccessful()
	setup.Command("db:seed demo --force").AssertSuccessful()
	setup.Command("flint:admin:create "+independentEmail,
		laraveltest.Answer("Administrator password", independentSecret),
		laraveltest.Answer("Repeat the administrator password", independentSecret),
	).AssertSuccessful()

	hostOwner, err := db.Table("users").WhereEq("email", seeders.DemoEmail).First[struct{ ID int64 }](setup.Context())
	if err != nil {
		t.Fatal(err)
	}
	adminOwner, err := db.Table("flint_admin_accounts").WhereEq("email", independentEmail).First[struct{ ID int64 }](setup.Context())
	if err != nil || hostOwner.ID <= 0 || hostOwner.ID != adminOwner.ID {
		t.Fatalf("test needs two owner directories with identical IDs, got %d/%d (%v)", hostOwner.ID, adminOwner.ID, err)
	}
	browser := openStarterBrowser(t, options, panel)

	// Mint a host API token via POST /api/tokens in independent starter mode.
	mintBody, err := json.Marshal(map[string]any{
		"email":    seeders.DemoEmail,
		"password": seeders.DemoPassword,
		"name":     "External CLI",
		"scopes":   []string{"profile:read", "catalog:read"},
		"days":     30,
	})
	if err != nil {
		t.Fatalf("marshal mint payload: %v", err)
	}
	mintRes := browser.send(http.MethodPost, "/api/tokens", string(mintBody), http.Header{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
	})
	mintRes.wantStatus(t, http.StatusCreated)
	var minted struct {
		Token  string `json:"token"`
		Record struct {
			ID int64 `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(mintRes.body), &minted); err != nil {
		t.Fatalf("unmarshal minted token: %v", err)
	}
	if !strings.HasPrefix(minted.Token, "flint_") || minted.Record.ID <= 0 {
		t.Fatalf("unexpected minted token payload: %+v", minted)
	}

	bearer := http.Header{"Authorization": {"Bearer " + minted.Token}, "Accept": {"application/json"}}
	browser.send(http.MethodGet, "/api/me", "", bearer).wantStatus(t, http.StatusOK)
	browser.send(http.MethodGet, "/api/products", "", bearer).wantStatus(t, http.StatusOK)
	browser.send(http.MethodPost, "/api/products", `{"name":"Denied write","price":100,"sellerId":1}`, http.Header{
		"Authorization": {"Bearer " + minted.Token},
		"Content-Type":  {"application/json"},
		"Accept":        {"application/json"},
	}).wantStatus(t, http.StatusForbidden)

	// Sign in as independent Flint admin, search host token by owner email, and revoke it via AdminModule.
	browser.loginAdmin("")
	browser.get(hostSecurityURL).wantStatus(t, http.StatusNotFound)
	browser.send(http.MethodGet, sellersAPI, "", bearer).wantStatus(t, http.StatusUnauthorized)
	personalPage := browser.get("/admin/settings/api-tokens")
	personalPage.wantStatus(t, http.StatusOK)
	personalHeaders := http.Header{
		"Content-Type": {"application/json"}, "Accept": {"application/json"},
		"X-CSRF-TOKEN": {csrfMeta(t, personalPage.body)},
	}
	// Host opt-ins never widen the independent administrator's issuing policy.
	for _, invalid := range []map[string]any{
		{}, {"scopes": []string{"catalog:read", "*"}}, {"scopes": []string{"catalog:read"}, "days": 0},
	} {
		invalid["name"], invalid["current"] = "Denied", independentSecret
		body, err := json.Marshal(invalid)
		if err != nil {
			t.Fatal(err)
		}
		browser.send(http.MethodPost, hostTokensURL, string(body), personalHeaders).wantStatus(t, http.StatusUnprocessableEntity)
	}
	adminBody, err := json.Marshal(map[string]any{
		"name": "Independent reader", "scopes": []string{"catalog:read"}, "days": 7, "current": independentSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	adminRes := browser.send(http.MethodPost, "/admin/settings/api-tokens", string(adminBody), personalHeaders)
	adminRes.wantStatus(t, http.StatusCreated)
	var admin struct {
		Token  string `json:"token"`
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(adminRes.body), &admin); err != nil || admin.Token == "" ||
		admin.Record.ID != strconv.FormatInt(minted.Record.ID, 10) {
		t.Fatal("expected distinct token directories with matching first token IDs")
	}
	adminBearer := http.Header{"Authorization": {"Bearer " + admin.Token}, "Accept": {"application/json"}}
	browser.send(http.MethodGet, sellersAPI, "", adminBearer).wantStatus(t, http.StatusOK)
	browser.send(http.MethodGet, "/api/me", "", adminBearer).wantStatus(t, http.StatusUnauthorized)
	admins := browser.get("/admin/settings/admin-api-tokens")
	admins.wantStatus(t, http.StatusOK)
	if strings.Contains(admins.body, admin.Token) || !strings.Contains(admins.body, "Independent reader") ||
		strings.Contains(admins.body, "External CLI") {
		t.Fatal("administrator management must return only independent metadata")
	}
	tokensPage := browser.get("/admin/settings/user-api-tokens?q=" + url.QueryEscape(seeders.DemoEmail))
	tokensPage.wantStatus(t, http.StatusOK)
	if strings.Contains(tokensPage.body, "Independent reader") ||
		!strings.Contains(tokensPage.body, "External CLI") || !strings.Contains(tokensPage.body, seeders.DemoEmail) {
		t.Fatalf("expected External CLI and resolved owner email in independent admin view")
	}

	revokeRes := browser.send(
		http.MethodPost,
		"/admin/settings/user-api-tokens/"+strconv.FormatInt(minted.Record.ID, 10)+"/revoke",
		`{}`,
		http.Header{
			"Content-Type": {"application/json"},
			"Accept":       {"application/json"},
			"X-CSRF-TOKEN": {csrfMeta(t, tokensPage.body)},
		},
	)
	revokeRes.wantStatus(t, http.StatusOK)
	browser.send(http.MethodGet, "/api/me", "", bearer).wantStatus(t, http.StatusUnauthorized)

	browser.send(http.MethodGet, sellersAPI, "", adminBearer).wantStatus(t, http.StatusOK)
	browser.send(http.MethodPost, "/admin/settings/admin-api-tokens/"+admin.Record.ID+"/revoke", "{}", personalHeaders).
		wantStatus(t, http.StatusOK)
	browser.send(http.MethodGet, sellersAPI, "", adminBearer).wantStatus(t, http.StatusUnauthorized)

	defaultBody, err := json.Marshal(map[string]any{
		"name": "Independent default", "scopes": []string{"catalog:read"}, "current": independentSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	defaultRes := browser.send(http.MethodPost, hostTokensURL, string(defaultBody), personalHeaders)
	defaultRes.wantStatus(t, http.StatusCreated)
	var defaults struct {
		Record struct {
			CreatedAt time.Time `json:"createdAt"`
			ExpiresAt time.Time `json:"expiresAt"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(defaultRes.body), &defaults); err != nil ||
		defaults.Record.ExpiresAt.Sub(defaults.Record.CreatedAt) != 30*24*time.Hour {
		t.Fatal("omitted administrator token lifetime must default to 30 days")
	}

	// Verify opt-out removes API token endpoints cleanly.
	optOut := laraveltest.New(t, bootstrap.Options(databaseEnv(t, "memory").With(map[string]string{
		"FLINT_INDEPENDENT_AUTH": "true",
		"FLINT_ACCESS":           "true",
		"FLINT_DEMO_API_TOKENS":  "false",
	})))
	optOut.Command("migrate --force").AssertSuccessful()
	optOut.Get("/api/me").AssertNotFound()
	optOut.Get(sellersAPI).AssertNotFound()
}
