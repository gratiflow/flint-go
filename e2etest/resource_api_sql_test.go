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
	sqlFeedBulk       = sqlFeedPath + "/-/bulk-update"
	sqlFeedPublish    = sqlFeedPath + "/2/-/action.publish"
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

type sqlFeedHooks struct {
	patch, bulk atomic.Bool
}

func (h *sqlFeedHooks) afterWrite(ctx context.Context, op resource.Operation, row sqlFeedItem) error {
	if op != resource.Update {
		return nil
	}
	switch {
	case row.Name == "Rollback":
		stored, err := db.Table(row.TableName()).WhereEq("id", row.ID).First[sqlFeedItem](db.Writer(ctx))
		if err != nil {
			return err
		}
		h.patch.Store(db.InTransaction(ctx) && stored == row && stored.Revision == 3)
	case row.ID == 2 && row.Name == "Batch" && !h.bulk.Load():
		// Fail once, after both updates are visible, so the same request can be retried.
		rows, err := db.Table(row.TableName()).OrderBy("id").Get[sqlFeedItem](db.Writer(ctx))
		if err != nil {
			return err
		}
		h.bulk.Store(db.InTransaction(ctx) && row.Revision == 2 && slices.Equal(rows, []sqlFeedItem{
			{ID: 1, Name: "Batch", Note: sqlFeedSecret, Revision: 3}, row,
		}))
	default:
		return nil
	}
	return errors.New("private feed hook failure")
}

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
			var observed sqlFeedHooks
			app, panel, manager := sqlFeedApp(t, tc.backend, &observed)
			if got := db.From(app.Context()).Dialect(); got != tc.dialect {
				t.Fatalf("unexpected SQL dialect %v for %s", got, tc.backend.name)
			}
			checkSQLFeedTokens(t, app, panel, manager)
			if !observed.patch.Load() {
				t.Fatal("AfterWrite did not observe the new name and revision inside the failed update")
			}
			if !observed.bulk.Load() {
				t.Fatal("last AfterWrite did not observe both updated records inside the failed transaction")
			}
		})
	}
}

func sqlFeedApp(
	t *testing.T, backend sessionBackend, observed *sqlFeedHooks,
) (*laraveltest.Client, *flint.Panel, *settings.Manager) {
	t.Helper()
	// The independent account store is the only identity source in this host.
	panel := flint.New(flint.Config{}, adminauth.Module(), flint.Settings(), apitokens.IndependentModule(apitokens.Config{
		Scopes:     []apitokens.Scope{{Key: sqlTokenScope}, {Key: sqlWriteScope}},
		Management: &apitokens.ManagementConfig{Authorize: func(context.Context, apitokens.Action) error { return nil }},
	}))
	publish := api.Endpoint{Kind: api.Action, Key: "publish", Fields: []string{"name"}}
	publications := []api.Publication{{
		Name: sqlPublication, Resource: "feed-items", Path: "/feed", List: []string{"id", "name"}, PageSize: 5,
		Detail: []string{"name"}, Update: []string{"name"}, Authenticate: api.Bearer(panel.VerifyAdminToken),
		Endpoints: []api.Endpoint{{Kind: api.BulkUpdate, Fields: []string{"name"}}, publish},
		Authorize: func(ctx context.Context, op api.Operation) error {
			caller, ok := api.Current(ctx)
			if ok && (op == api.List || op == api.Detail) && slices.Contains(caller.Scopes, sqlTokenScope) {
				return nil
			}
			if ok && (op == api.Update || op == api.BulkUpdate || op == publish.Operation()) &&
				slices.Contains(caller.Scopes, sqlWriteScope) {
				return nil
			}
			return resource.ErrForbidden
		},
	}}
	manager, err := settings.NewWithPrefix[sqlFeedPrefix](settings.Config{
		Publications: publications,
		Editable:     map[string][]string{sqlPublication: {settings.List, settings.PageSize, settings.Operations}},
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
		Actions: []flint.RecordAction[sqlFeedItem]{
			flint.Action[sqlFeedItem](publish.Key, "Publish").
				Authorize(func(context.Context, sqlFeedItem) error { return nil }).
				Writes("name").Handle(func(context.Context, sqlFeedItem) (map[string]any, error) {
				return map[string]any{"name": "Published"}, nil
			}),
		},
		AfterWrite: observed.afterWrite,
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
	if err := db.Table(sqlFeedItem{}.TableName()).Insert(app.Context(),
		db.Values{"id": 1, "name": "Atlas", "note": sqlFeedSecret, "revision": 1},
		db.Values{"id": 2, "name": "Draft", "note": sqlFeedSecret, "revision": 1},
	); err != nil {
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
	caller.PostJSON(sqlFeedPublish, map[string]string{"revision": "1"}).AssertForbidden()
	caller.PostJSON(sqlFeedBulk, sqlFeedBatch("1", "1")).AssertForbidden()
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
		assertSQLFeedPair(t, ctx, "Updated", 2, "Draft", 1)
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
	checkSQLFeedCommands(t, ctx, caller, manager)
	if err := manager.RevokeGrant(ctx, sqlPublication, id); err != nil {
		t.Fatal(err)
	}
	caller.PatchJSON(path, sqlFeedChange("3", "Revoked")).AssertForbidden()
	caller.PostJSON(sqlFeedBulk, sqlFeedBatch("3", "3")).AssertForbidden()
	caller.PostJSON(sqlFeedPublish, map[string]string{"revision": "3"}).AssertForbidden()
	assertSQLFeedPair(t, ctx, "Batch", 3, "Published", 3)
}

func sqlFeedBatch(first, second string) map[string]any {
	return map[string]any{
		"records": []resource.RevisionedID{{ID: "1", Revision: first}, {ID: "2", Revision: second}},
		"values":  map[string]string{"name": "Batch"}, "confirmed": true,
	}
}

func assertSQLFeedPair(t *testing.T, ctx context.Context, first string, rev1 int64, second string, rev2 int64) {
	t.Helper()
	rows, err := db.Table(sqlFeedItem{}.TableName()).OrderBy("id").Get[sqlFeedItem](db.Writer(ctx))
	if err != nil || !slices.Equal(rows, []sqlFeedItem{
		{ID: 1, Name: first, Note: sqlFeedSecret, Revision: rev1},
		{ID: 2, Name: second, Note: sqlFeedSecret, Revision: rev2},
	}) {
		t.Fatalf("unexpected feed rows: %+v, %v", rows, err)
	}
}

func checkSQLFeedCommands(t *testing.T, ctx context.Context, caller *laraveltest.Client, manager *settings.Manager) {
	t.Helper()
	selectOperations := func(endpoints ...string) {
		t.Helper()
		current, err := manager.ReadForUpdate(ctx, sqlPublication)
		if err != nil {
			t.Fatal(err)
		}
		out, err := manager.Update(ctx, sqlPublication, resource.UpdateCommand{
			Revision: current.Revision, Values: map[string]any{
				settings.Operations: append([]string{"list", "detail", "update"}, endpoints...),
			},
		})
		if err != nil || !out.Changed {
			t.Fatalf("select live endpoints %v: %v", endpoints, err)
		}
	}
	batch := sqlFeedBatch("2", "1")
	selectOperations("action.publish:name")
	caller.PostJSON(sqlFeedBulk, batch).AssertForbidden()
	selectOperations("bulk-update:name")
	caller.PostJSON(sqlFeedPublish, map[string]string{"revision": "1"}).AssertForbidden()
	assertSQLFeedPair(t, ctx, "Updated", 2, "Draft", 1)

	caller.PostJSON(sqlFeedBulk, batch).AssertInternalServerError().AssertDontSee("private feed hook failure")
	assertSQLFeedPair(t, ctx, "Updated", 2, "Draft", 1)
	caller.PostJSON(sqlFeedBulk, batch).AssertNoContent()
	assertSQLFeedPair(t, ctx, "Batch", 3, "Batch", 2)
	caller.PostJSON(sqlFeedBulk, batch).AssertConflict()
	assertSQLFeedPair(t, ctx, "Batch", 3, "Batch", 2)

	selectOperations("bulk-update:name", "action.publish:name")
	caller.PostJSON(sqlFeedPublish, map[string]string{"revision": "2"}).AssertOK().
		AssertJSONPath("changed", 1).AssertJSONPath("records.0.id", "2").
		AssertJSONPath("records.0.revision", "3").AssertDontSee(sqlFeedSecret)
	assertSQLFeedPair(t, ctx, "Batch", 3, "Published", 3)
}
