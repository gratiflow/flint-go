package main_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
)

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

	// 1. Open Settings -> API tokens in host mode and issue a profile:read token.
	page := client.Get("/admin/settings/api-tokens").AssertOK()
	page.AssertInertia("Flint/Settings/APITokens")
	page.AssertProp("apiTokens.canIssue", true)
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
	app.WithToken(catalogIssued.Token).Get("/api/products").AssertOK()

	sellerID, err := db.SelectOne[int64](app.Context(), "SELECT id FROM demo_sellers ORDER BY id LIMIT 1")
	if err != nil || sellerID <= 0 {
		t.Fatalf("load demo seller id: %d, %v", sellerID, err)
	}
	app.WithToken(catalogIssued.Token).PostJSON("/api/products", map[string]any{
		"name":        "API Desk Lamp",
		"nameEnglish": "API Desk Lamp",
		"price":       4900,
		"sellerId":    sellerID,
	}).AssertStatus(http.StatusCreated).AssertJSONPath("data.name", "API Desk Lamp")

	// 4. Inspect both tokens in Settings -> Project settings -> User API tokens with owner email resolved.
	adminPage := client.Get("/admin/settings/user-api-tokens").AssertOK()
	adminPage.AssertInertia("Flint/Settings/APITokensAdmin")
	adminPage.AssertProp("apiTokensAdmin.total", float64(2))
	if !strings.Contains(adminPage.Body, seeders.DemoEmail) {
		t.Fatalf("expected resolved owner email %q in admin token view", seeders.DemoEmail)
	}

	// 5. Revoke profile token via Flint UI -> /api/me immediately returns 401.
	client.WithHeader("X-CSRF-TOKEN", csrf).PostJSON(issued.Record.RevokeURL, map[string]any{}).AssertOK()
	app.WithToken(issued.Token).Get("/api/me").AssertStatus(http.StatusUnauthorized)

	// 6. Revoke current catalog token via DELETE /api/tokens/current -> /api/products returns 401.
	app.WithToken(catalogIssued.Token).Delete("/api/tokens/current").AssertStatus(http.StatusNoContent)
	app.WithToken(catalogIssued.Token).Get("/api/products").AssertStatus(http.StatusUnauthorized)
}

func TestStarterIndependentAPITokensAndDemoAPI(t *testing.T) {
	t.Parallel()
	env := databaseEnv(t, "memory").With(map[string]string{
		"FLINT_INDEPENDENT_AUTH": "true",
		"FLINT_ACCESS":           "true",
	})
	app := laraveltest.New(t, bootstrap.Options(env))
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo --force").AssertSuccessful()

	// Mint a host API token via POST /api/tokens in independent starter mode.
	mintRes := app.PostJSON("/api/tokens", map[string]any{
		"email":    seeders.DemoEmail,
		"password": seeders.DemoPassword,
		"name":     "External CLI",
		"scopes":   []string{"profile:read", "catalog:read"},
		"days":     30,
	}).AssertStatus(http.StatusCreated)
	var minted struct {
		Token  string `json:"token"`
		Record struct {
			ID int64 `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(mintRes.Body), &minted); err != nil {
		t.Fatalf("unmarshal minted token: %v", err)
	}
	if !strings.HasPrefix(minted.Token, "flint_") || minted.Record.ID <= 0 {
		t.Fatalf("unexpected minted token payload: %+v", minted)
	}

	app.WithToken(minted.Token).Get("/api/me").AssertOK().AssertJSONPath("user.email", seeders.DemoEmail)
	app.WithToken(minted.Token).Get("/api/products").AssertOK()
	app.WithToken(minted.Token).PostJSON("/api/products", map[string]any{
		"name": "Denied write", "price": 100, "sellerId": 1,
	}).AssertStatus(http.StatusForbidden)

	// Verify opt-out removes API token endpoints cleanly.
	optOut := laraveltest.New(t, bootstrap.Options(env.With(map[string]string{
		"FLINT_DEMO_API_TOKENS": "false",
	})))
	optOut.Command("migrate --force").AssertSuccessful()
	optOut.Get("/api/me").AssertNotFound()
}
