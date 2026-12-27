//go:build !flintfast

package e2etest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/settings"
	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const (
	sqlPublication    = "feed"
	sqlTokenScope     = "feed:read"
	sqlFeedPath       = "/api/feed"
	sqlPersonalTokens = "/admin/settings/api-tokens"
	sqlManagedTokens  = "/admin/settings/admin-api-tokens"
)

type sqlFeedPrefix struct{}

func (sqlFeedPrefix) TablePrefix() string { return policyPrefix }

type sqlFeedItem struct {
	ID   int64  `db:"id,pk"`
	Name string `db:"name"`
}

func (sqlFeedItem) TableName() string { return "resource_api_feed_items" }

// Use the resource fixture, which is serialized with this package by
// test-integration-db. The admin fixture already has a different migration set.
func TestResourceAPIIndependentTokensSQLDialects(t *testing.T) {
	for _, tc := range []struct {
		backend sessionBackend
		dialect db.Dialect
	}{
		{sessionBackend{"sqlite", "", sqlite.Driver}, db.SQLite},
		{sessionBackend{"postgres", "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver}, db.Postgres},
		{sessionBackend{"mysql", "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver}, db.MySQL},
	} {
		t.Run(tc.backend.name, func(t *testing.T) {
			app, panel, manager := sqlFeedApp(t, tc.backend)
			if got := db.From(app.Context()).Dialect(); got != tc.dialect {
				t.Fatalf("unexpected SQL dialect %v for %s", got, tc.backend.name)
			}
			checkSQLFeedTokens(t, app, panel, manager)
		})
	}
}

func sqlFeedApp(t *testing.T, backend sessionBackend) (*laraveltest.Client, *flint.Panel, *settings.Manager) {
	t.Helper()
	// The independent account store is the only identity source in this host.
	panel := flint.New(flint.Config{}, adminauth.Module(), flint.Settings(), apitokens.IndependentModule(apitokens.Config{
		Scopes:     []apitokens.Scope{{Key: sqlTokenScope}},
		Management: &apitokens.ManagementConfig{Authorize: func(context.Context, apitokens.Action) error { return nil }},
	}))
	publications := []api.Publication{{
		Name: sqlPublication, Resource: "feed-items", Path: "/feed", List: []string{"id", "name"}, PageSize: 5,
		Authenticate: api.Bearer(panel.VerifyAdminToken),
		Authorize: func(ctx context.Context, op api.Operation) error {
			if caller, ok := api.Current(ctx); ok && op == api.List && slices.Contains(caller.Scopes, sqlTokenScope) {
				return nil
			}
			return resource.ErrForbidden
		},
	}}
	manager, err := settings.NewWithPrefix[sqlFeedPrefix](settings.Config{
		Publications: publications, Editable: map[string][]string{sqlPublication: {settings.List, settings.PageSize}},
		Authorize: func(ctx context.Context, _ resource.Operation) error {
			if actor, ok := flint.PrincipalFrom(ctx); ok && actor.Namespace == "flint-admin" {
				return nil
			}
			return resource.ErrForbidden
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	items := flint.Model(flint.Resource[sqlFeedItem]{
		Key: "feed-items", Title: "Feed items", ReadOnly: true, Scope: flint.AllRows[sqlFeedItem],
		Authorize: func(context.Context, resource.Operation, *sqlFeedItem) error { return nil },
		Fields:    []flint.Field{fields.Integer("id", "ID"), fields.Text("name", "Name")},
	})
	server, err := api.New(api.Config{
		Resources: []flint.Registration{items}, Publications: publications, Settings: manager.Settings, Grant: manager.Grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	options := backend.options(t, panel)
	options.Packages = append(options.Packages, server)
	options.Migrations = append(options.Migrations, manager.Migration(), db.Migration{
		Name: "2026_12_28_100000_resource_api_feed_items", Run: func(ctx context.Context) error {
			return schema.Create(ctx, sqlFeedItem{}.TableName(), func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
			})
		},
	})
	app := startPolicyBrowser(t, options, true)
	if err := manager.Seed(app.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.Table(sqlFeedItem{}.TableName()).Insert(app.Context(), db.Values{"id": 1, "name": "Atlas"}); err != nil {
		t.Fatal(err)
	}
	return app, panel, manager
}

func checkSQLFeedTokens(t *testing.T, app *laraveltest.Client, panel *flint.Panel, manager *settings.Manager) {
	t.Helper()
	browser := app.Client.WithoutRedirects()
	cookie := loginForCookie(t, browser)
	page := sendAdminCookieRequest(t, browser, http.MethodGet, sqlPersonalTokens, nil, cookie).
		AssertOK().AssertProp("apiTokens.canIssue", true)
	csrf := page.Request.Session().Token()
	body, err := json.Marshal(map[string]any{
		"name": "SQL reader", "scopes": []string{sqlTokenScope}, "days": 7, "current": recoveryPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	issued := sendAdminJSONRequest(t, browser, http.MethodPost, sqlPersonalTokens, string(body), cookie, csrf).AssertCreated()
	token := issued.JSON[struct {
		Token  string `json:"token"`
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}]()
	if token.Token == "" || token.Record.ID == "" {
		t.Fatal("missing administrator credential or metadata")
	}
	catalog := sendAdminCookieRequest(t, browser, http.MethodGet, sqlManagedTokens+"?q=reader", nil, cookie).AssertOK().
		AssertProp("apiTokensAdmin.tokens.0.id", token.Record.ID).AssertProp("apiTokensAdmin.tokens.0.ownerEmail", recoveryEmail)
	if strings.Contains(catalog.Body, token.Token) {
		t.Fatal("the management screen exposed the one-time credential")
	}

	p, scopes, err := panel.VerifyAdminToken(app.Context(), token.Token)
	if err != nil || p.Namespace != "flint-admin" || !slices.Equal(scopes, []string{sqlTokenScope}) {
		t.Fatalf("verify independent administrator: %v", err)
	}
	ctx := flint.WithPrincipal(app.Context(), p)
	identity := api.Identity{Principal: p, CredentialID: api.BearerID(token.Token)}
	caller := app.WithToken(token.Token)
	caller.GetJSON(sqlFeedPath).AssertForbidden()
	if err := manager.Enroll(ctx, sqlPublication, identity); err != nil {
		t.Fatal(err)
	}
	caller.GetJSON(sqlFeedPath).AssertOK().AssertJSONPath("pageSize", 5).AssertJSONPath("items.0.name", "Atlas")
	narrowSQLFeed(t, ctx, manager)
	caller.GetJSON(sqlFeedPath).AssertOK().AssertJSONPath("pageSize", 1).
		AssertJSONPath("items.0.id", "1").AssertJSONMissingPath("items.0.name")
	if err := manager.RevokeGrant(ctx, sqlPublication, identity); err != nil {
		t.Fatal(err)
	}
	caller.GetJSON(sqlFeedPath).AssertForbidden()
	if err := manager.Enroll(ctx, sqlPublication, identity); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("revoked grant could be replaced: %v", err)
	}
	revoke := sqlManagedTokens + "/" + token.Record.ID + "/revoke"
	sendAdminJSONRequest(t, browser, http.MethodPost, revoke, "{}", cookie, csrf).AssertOK()
	caller.GetJSON(sqlFeedPath).AssertUnauthorized()
	sendAdminCookieRequest(t, browser, http.MethodGet, sqlPersonalTokens, nil, cookie).
		AssertOK().AssertPropMissing("apiTokens.tokens.0")
}

func narrowSQLFeed(t *testing.T, ctx context.Context, m *settings.Manager) {
	t.Helper()
	current, err := m.ReadForUpdate(ctx, sqlPublication)
	if err != nil || current.Revision == "" {
		t.Fatalf("read settings revision: %v", err)
	}
	cmd := resource.UpdateCommand{Revision: current.Revision, Values: map[string]any{
		settings.List: []string{"id"}, settings.PageSize: 1,
	}}
	result, err := m.Update(ctx, sqlPublication, cmd)
	if err != nil || !result.Changed || result.Record.Revision == current.Revision {
		t.Fatalf("update publication limits: %v", err)
	}
	if _, err := m.Update(ctx, sqlPublication, cmd); !errors.As(err, new(*resource.ConflictError)) {
		t.Fatalf("stale revision was not rejected: %v", err)
	}
	if err := m.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	limits, err := m.Settings(ctx, sqlPublication)
	if err != nil || limits == nil || limits.PageSize != 1 || !slices.Equal(limits.Fields[api.List], []string{"id"}) {
		t.Fatalf("new limits did not survive seeding: %v", err)
	}
}
