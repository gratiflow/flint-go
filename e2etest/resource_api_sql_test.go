//go:build !flintfast

package e2etest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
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
	sqlWriteScope     = "feed:write"
	sqlFeedSecret     = "private note"
	sqlFeedPath       = "/api/feed"
	sqlPersonalTokens = "/admin/settings/api-tokens"
	sqlManagedTokens  = "/admin/settings/admin-api-tokens"
)

type sqlFeedPrefix struct{}

func (sqlFeedPrefix) TablePrefix() string { return policyPrefix }

type sqlFeedItem struct {
	ID       int64  `db:"id,pk"`
	Name     string `db:"name"`
	Note     string `db:"note"`
	Revision int64  `db:"revision"`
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
			var observed atomic.Bool
			app, panel, manager := sqlFeedApp(t, tc.backend, &observed)
			if got := db.From(app.Context()).Dialect(); got != tc.dialect {
				t.Fatalf("unexpected SQL dialect %v for %s", got, tc.backend.name)
			}
			checkSQLFeedTokens(t, app, panel, manager)
			if !observed.Load() {
				t.Fatal("AfterWrite did not observe the new name and revision inside the failed update")
			}
		})
	}
}

func sqlFeedApp(
	t *testing.T, backend sessionBackend, observed *atomic.Bool,
) (*laraveltest.Client, *flint.Panel, *settings.Manager) {
	t.Helper()
	// The independent account store is the only identity source in this host.
	panel := flint.New(flint.Config{}, adminauth.Module(), flint.Settings(), apitokens.IndependentModule(apitokens.Config{
		Scopes:     []apitokens.Scope{{Key: sqlTokenScope}, {Key: sqlWriteScope}},
		Management: &apitokens.ManagementConfig{Authorize: func(context.Context, apitokens.Action) error { return nil }},
	}))
	publications := []api.Publication{{
		Name: sqlPublication, Resource: "feed-items", Path: "/feed", List: []string{"id", "name"}, PageSize: 5,
		Detail: []string{"name"}, Update: []string{"name"}, Authenticate: api.Bearer(panel.VerifyAdminToken),
		Authorize: func(ctx context.Context, op api.Operation) error {
			caller, ok := api.Current(ctx)
			if ok && (op == api.List || op == api.Detail) && slices.Contains(caller.Scopes, sqlTokenScope) {
				return nil
			}
			if ok && op == api.Update && slices.Contains(caller.Scopes, sqlWriteScope) {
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
		Key: "feed-items", Title: "Feed items", Concurrency: flint.Revision("revision"), Scope: flint.AllRows[sqlFeedItem],
		Authorize: func(context.Context, resource.Operation, *sqlFeedItem) error { return nil },
		Fields: []flint.Field{
			fields.Integer("id", "ID"), fields.Text("name", "Name", fields.Editable()),
			fields.Text("note", "Note", fields.Editable()),
		},
		AfterWrite: func(ctx context.Context, op resource.Operation, row sqlFeedItem) error {
			if op != resource.Update || row.Name != "Rollback" {
				return nil
			}
			stored, err := db.Table(row.TableName()).WhereEq("id", row.ID).First[sqlFeedItem](db.Writer(ctx))
			if err != nil {
				return err
			}
			observed.Store(db.InTransaction(ctx) && stored == row && stored.Revision == 3)
			return errors.New("private feed hook failure")
		},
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
				table.String("note")
				table.BigInteger("revision")
			})
		},
	})
	app := startPolicyBrowser(t, options, true)
	if err := manager.Seed(app.Context()); err != nil {
		t.Fatal(err)
	}
	seed := db.Values{"id": 1, "name": "Atlas", "note": sqlFeedSecret, "revision": 1}
	if err := db.Table(sqlFeedItem{}.TableName()).Insert(app.Context(), seed); err != nil {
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
	token := issueSQLFeedToken(t, app, cookie, csrf, "SQL reader", sqlTokenScope)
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
	caller.PatchJSON(sqlFeedPath+"/1", sqlFeedChange("1", "Denied")).AssertForbidden()
	writer := issueSQLFeedToken(t, app, cookie, csrf, "SQL editor", sqlTokenScope, sqlWriteScope)
	checkSQLFeedWrites(t, app, panel, manager, writer.Token)
	remove := sqlManagedTokens + "/" + writer.Record.ID + "/revoke"
	sendAdminJSONRequest(t, browser, http.MethodPost, remove, "{}", cookie, csrf).AssertOK()
	narrowSQLFeed(t, ctx, manager)
	caller.GetJSON(sqlFeedPath).AssertOK().AssertJSONPath("pageSize", 1).
		AssertJSONPath("items.0.id", "1").AssertJSONMissingPath("items.0.name")
	if err := manager.RevokeGrant(ctx, sqlPublication, identity); err != nil {
		t.Fatal(err)
	}
	caller.GetJSON(sqlFeedPath).AssertForbidden()
	if err := manager.Migration().Run(ctx); err != nil {
		t.Fatalf("repeat publication migration: %v", err)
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

type sqlIssuedToken struct {
	Token  string `json:"token"`
	Record struct {
		ID string `json:"id"`
	} `json:"record"`
}

func issueSQLFeedToken(
	t *testing.T, app *laraveltest.Client, cookie *http.Cookie, csrf, name string, scopes ...string,
) sqlIssuedToken {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"name": name, "scopes": scopes, "days": 7, "current": recoveryPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	browser := app.Client.WithoutRedirects()
	issued := sendAdminJSONRequest(t, browser, http.MethodPost, sqlPersonalTokens, string(body), cookie, csrf).AssertCreated()
	token := issued.JSON[sqlIssuedToken]()
	if token.Token == "" || token.Record.ID == "" {
		t.Fatal("missing administrator credential or metadata")
	}
	return token
}

func sqlFeedChange(revision, name string) map[string]any {
	return map[string]any{"revision": revision, "values": map[string]string{"name": name}}
}

func checkSQLFeedWrites(t *testing.T, app *laraveltest.Client, panel *flint.Panel, manager *settings.Manager, token string) {
	t.Helper()
	p, scopes, err := panel.VerifyAdminToken(app.Context(), token)
	if err != nil || !slices.Contains(scopes, sqlWriteScope) {
		t.Fatalf("verify independent editor: %v", err)
	}
	ctx := flint.WithPrincipal(app.Context(), p)
	id := api.Identity{Principal: p, CredentialID: api.BearerID(token)}
	const path = sqlFeedPath + "/1"
	caller := app.WithToken(token)
	caller.PatchJSON(path, sqlFeedChange("1", "Denied")).AssertForbidden()
	if err := manager.Enroll(ctx, sqlPublication, id); err != nil {
		t.Fatal(err)
	}
	caller.GetJSON(path).AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONPath("revision", "1").
		AssertJSONMissingPath("data.note")
	caller.PatchJSON(path, sqlFeedChange("1", "Updated")).AssertOK().AssertExactJSON(map[string]string{"id": "1", "revision": "2"})
	assertStored := func() {
		t.Helper()
		stored, err := db.Table(sqlFeedItem{}.TableName()).WhereEq("id", 1).First[sqlFeedItem](db.Writer(ctx))
		if err != nil || stored != (sqlFeedItem{ID: 1, Name: "Updated", Note: sqlFeedSecret, Revision: 2}) {
			t.Fatalf("unexpected feed row after PATCH: %+v, %v", stored, err)
		}
	}
	assertStored()
	caller.PatchJSON(path, map[string]any{
		"revision": "2", "values": map[string]string{"name": "Partial", "note": "Exposed"},
	}).AssertUnprocessable().AssertDontSee(sqlFeedSecret)
	assertStored()
	caller.PatchJSON(path, sqlFeedChange("1", "Stale")).AssertConflict().AssertDontSee(sqlFeedSecret)
	assertStored()
	caller.PatchJSON(path, sqlFeedChange("2", "Rollback")).AssertInternalServerError().AssertDontSee("private feed hook failure")
	assertStored()
	caller.GetJSON(path).AssertOK().AssertJSONPath("data.name", "Updated").AssertJSONPath("revision", "2")
	if err := manager.RevokeGrant(ctx, sqlPublication, id); err != nil {
		t.Fatal(err)
	}
	caller.PatchJSON(path, sqlFeedChange("2", "Revoked")).AssertForbidden()
	assertStored()
}
