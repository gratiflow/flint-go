package main_test

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
)

const (
	hostIssueURL  = "/api/tokens"
	allowWildcard = "FLINT_API_TOKENS_ALLOW_WILDCARD"
	allowNoExpiry = "FLINT_API_TOKENS_ALLOW_NO_EXPIRY"
)

func TestStarterHostTokenDefaults(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                string
		wildcard, permanent bool
	}{
		{"defaults", false, false},
		{"only wildcard", true, false},
		{"only permanent", false, true},
		{"both", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{}
			if tt.wildcard || tt.permanent {
				env[allowWildcard], env[allowNoExpiry] = strconv.FormatBool(tt.wildcard), strconv.FormatBool(tt.permanent)
			}
			app := hostSecurityApp(t, env)
			client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
			page := client.Get(hostTokensURL).AssertOK().AssertProp("apiTokens.defaultLifetimeDays", float64(30))
			page.AssertProp("apiTokens.allowWildcard", tt.wildcard).AssertProp("apiTokens.allowNoExpiry", tt.permanent)
			settings := client.WithHeader("X-CSRF-TOKEN", page.Request.Session().Token())
			for _, target := range []string{hostIssueURL, hostTokensURL} {
				checkHostTokenPolicy(t, app, settings, target, tt.wildcard, tt.permanent)
			}
			if tt.wildcard {
				before := hostTokenCount(t, app)
				response := app.PostJSON(hostIssueURL, map[string]any{
					"name": "Denied", "email": "reader@example.test", "password": seeders.DemoPassword, "scopes": []string{"*"},
				})
				if response.Status != http.StatusForbidden || hostTokenCount(t, app) != before {
					t.Fatalf("ordinary user requested full access, got %d", response.Status)
				}
			}
		})
	}
}

func hostTokenCount(t *testing.T, app *laraveltest.Client) int {
	t.Helper()
	n, err := db.Table("personal_access_tokens").Count(app.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func checkHostTokenPolicy(t *testing.T, app, settings *laraveltest.Client, target string, wildcard, permanent bool) {
	t.Helper()
	profile := []string{"profile:read"}
	full := []string{"*"}
	mixed := []string{"profile:read", "*"}
	// Only the API has an existing profile-only choice for omitted scopes.
	for _, tt := range []struct {
		fields  map[string]any
		allowed bool
		scopes  []string
		days    int
	}{
		{map[string]any{}, target == hostIssueURL, profile, 30},
		{map[string]any{"scopes": nil}, false, nil, 0},
		{map[string]any{"scopes": []string{}}, false, nil, 0},
		{map[string]any{"scopes": profile}, true, profile, 30},
		{map[string]any{"scopes": profile, "days": -1}, false, nil, 0},
		{map[string]any{"scopes": profile, "days": 1}, target == hostIssueURL, profile, 1},
		{map[string]any{"scopes": profile, "days": 90}, true, profile, 90},
		{map[string]any{"scopes": profile, "days": 91}, false, nil, 0},
		{map[string]any{"scopes": mixed}, wildcard, full, 30},
		{map[string]any{"scopes": profile, "days": 0}, permanent, profile, 0},
		{map[string]any{"scopes": full, "days": 0}, wildcard && permanent, full, 0},
	} {
		body := tt.fields
		body["name"] = "Policy check"
		client := settings
		if target == hostIssueURL {
			body["email"], body["password"] = seeders.DemoEmail, seeders.DemoPassword
			client = app
		} else {
			body["current"] = seeders.DemoPassword
		}
		before := hostTokenCount(t, app)
		res := client.PostJSON(target, body)
		if !tt.allowed {
			if res.Status != http.StatusUnprocessableEntity || hostTokenCount(t, app) != before {
				t.Fatalf("%s scopes %v days %v: want 422 without issuance, got %d", target, body["scopes"], body["days"], res.Status)
			}
			continue
		}
		if res.Status != http.StatusCreated || hostTokenCount(t, app) != before+1 {
			t.Fatalf("%s scopes %v days %v: want one token, got %d", target, body["scopes"], body["days"], res.Status)
		}
		secret := res.JSON[struct {
			Token string `json:"token"`
		}]().Token
		info := app.WithToken(secret).Get("/api/me").AssertOK().JSON[struct {
			Token auth.PersonalAccessToken `json:"token"`
		}]().Token
		if !slices.Equal(info.Scopes, tt.scopes) || (info.ExpiresAt == nil) != (tt.days == 0) ||
			info.ExpiresAt != nil && info.ExpiresAt.Sub(info.CreatedAt) != time.Duration(tt.days)*24*time.Hour {
			t.Fatalf("unexpected scopes or lifetime for %v days %v", body["scopes"], body["days"])
		}
	}
}

func TestStarterHostLegacyToken(t *testing.T) {
	// Close the first app before reopening its database with tighter defaults.
	env := databaseEnv(t, "cookie").With(map[string]string{"BCRYPT_ROUNDS": "4"})
	var secret string
	t.Run("issue before tightening policy", func(t *testing.T) {
		app := laraveltest.New(t, bootstrap.Options(env.With(map[string]string{allowWildcard: "true", allowNoExpiry: "true"})))
		app.Command("migrate --force").AssertSuccessful()
		app.Command("db:seed demo --force").AssertSuccessful()
		secret = app.PostJSON(hostIssueURL, map[string]any{
			"email": seeders.DemoEmail, "password": seeders.DemoPassword,
			"name": "Legacy", "scopes": []string{"*"}, "days": 0,
		}).AssertCreated().JSON[struct {
			Token string `json:"token"`
		}]().Token
	})
	t.Run("restore defaults", func(t *testing.T) {
		app := laraveltest.New(t, bootstrap.Options(env))
		app.Command("migrate --force").AssertSuccessful()
		app.WithToken(secret).Get("/api/me").AssertOK().AssertJSONPath("token.scopes.0", "*").AssertJSONPath("token.expires_at", nil)
		app.WithToken(secret).Get("/api/products").AssertOK()
		client := hostBrowser(t, app, seeders.DemoEmail, seeders.DemoPassword)
		page := client.Get(hostTokensURL).AssertOK().AssertProp("apiTokens.tokens.0.scopes.0", "*").
			AssertPropMissing("apiTokens.tokens.0.expiresAt")
		client.WithHeader("X-CSRF-TOKEN", page.Request.Session().Token()).
			PostJSON(page.Prop[string]("apiTokens.tokens.0.revokeUrl"), map[string]any{}).AssertOK()
		app.WithToken(secret).Get("/api/me").AssertUnauthorized()
	})
}
