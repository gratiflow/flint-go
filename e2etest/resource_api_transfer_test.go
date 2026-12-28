//go:build !flintfast

package e2etest_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/schema"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/apitokens"
	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestIndependentTokenImportWithPanelPrefix(t *testing.T) {
	// RefreshDatabase migrates one numbered copy per fixture and test binary.
	// The resource fixture's copy already has the feed without import migrations.
	for _, tc := range []struct {
		backend sessionBackend
		dialect db.Dialect
	}{
		{sessionBackend{"sqlite", "", sqlite.Driver}, db.SQLite},
		{sessionBackend{"postgres", "FLINT_TEST_IMPORT_POSTGRES_URL", postgres.Driver}, db.Postgres},
		{sessionBackend{"mysql", "FLINT_TEST_IMPORT_MYSQL_URL", mysql.Driver}, db.MySQL},
	} {
		t.Run(tc.backend.name, func(t *testing.T) {
			checkIndependentTokenImport(t, tc.backend, tc.dialect)
		})
	}
}

func checkIndependentTokenImport(t *testing.T, backend sessionBackend, dialect db.Dialect) {
	t.Helper()
	panel := flint.New(flint.Config{Authorize: func(_ context.Context, principal flint.Principal) error {
		if principal.Namespace != "flint-admin" {
			return resource.ErrForbidden
		}
		return nil
	}}, adminauth.Module(), flint.Settings(), apitokens.IndependentModule(apitokens.Config{
		Scopes:     []apitokens.Scope{{Key: sqlWriteScope}},
		Management: &apitokens.ManagementConfig{Authorize: func(context.Context, apitokens.Action) error { return nil }},
	}))
	options := backend.options(t, panel)
	cfg := sqlImportConfig(panel)
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	options.Packages = append(options.Packages, server)
	options.Migrations = append(options.Migrations, cfg.Journal.Migrations()...)
	options.Migrations = append(options.Migrations, operations.ImportMigrations(policyPrefix)...)
	items := sqlFeedItem{}.TableName()
	options.Migrations = append(options.Migrations, db.Migration{
		Name: "2026_12_28_110000_resource_api_import_items", Run: func(ctx context.Context) error {
			return schema.Create(ctx, items, func(table *schema.Blueprint) {
				table.ID()
				table.String("name").Unique()
				table.String("note")
				table.BigInteger("revision")
			})
		},
	})
	app := startPolicyBrowser(t, options, true)
	if got := db.From(app.Context()).Dialect(); got != dialect {
		t.Fatalf("unexpected SQL dialect %v for %s", got, backend.name)
	}
	browser := app.Client.WithoutRedirects()
	cookie := loginForCookie(t, browser)
	csrf := sendAdminCookieRequest(t, browser, http.MethodGet, sqlPersonalTokens, nil, cookie).AssertOK().Request.Session().Token()
	token := issueSQLFeedToken(t, app, cookie, csrf, "Importer", sqlWriteScope)
	client := app.WithToken(token.Token)
	form := url.Values{"format": {"csv"}}
	file := webtest.File{Field: "file", Name: "feed.csv", Content: []byte("name,note\nDraft,order\n")}
	preview := client.Upload(sqlFeedPath+"/-/import-preview", form, file).AssertOK().AssertJSONPath("create", 1)
	app.AssertDatabaseEmpty(items).AssertDatabaseEmpty(policyPrefix + "import_results")
	form.Set("confirmation", preview.JSON[operations.ImportPreview]().Confirmation)
	if err = db.Table(items).Insert(app.Context(), db.Values{"name": "Other", "note": "order", "revision": 1}); err != nil {
		t.Fatal(err)
	}
	client.Upload(sqlFeedPath+"/-/import-apply", form, file).AssertConflict()
	app.AssertDatabaseCount(items, 1).AssertDatabaseEmpty(policyPrefix + "import_results")
	if _, err = db.Table(items).WhereEq("name", "Other").Delete(app.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		client.Upload(sqlFeedPath+"/-/import-apply", form, file).AssertOK().AssertJSONPath("created", 1)
		app.AssertDatabaseCount(items, 1).AssertDatabaseHas(items, db.Values{"name": "Draft", "note": "order"})
		app.AssertDatabaseCount(policyPrefix+"import_results", 1)
		app.AssertDatabaseCount("feed_audit_events", 1)
	}
	remove := sqlManagedTokens + "/" + token.Record.ID + "/revoke"
	sendAdminJSONRequest(t, browser, http.MethodPost, remove, "{}", cookie, csrf).AssertOK()
	client.Upload(sqlFeedPath+"/-/import-apply", form, file).AssertUnauthorized()
}

func sqlImportConfig(panel *flint.Panel) api.Config {
	items := flint.Model(flint.Resource[sqlFeedItem]{
		Key: "feed-items", Title: "Feed items", Concurrency: flint.Revision("revision"), Scope: flint.AllRows[sqlFeedItem],
		Authorize: func(context.Context, resource.Operation, *sqlFeedItem) error { return nil },
		Fields: []flint.Field{
			fields.Text("name", "Name", fields.Editable()), fields.Text("note", "Note", fields.Editable()),
		},
		History: history.For[sqlFeedItem]().Fields("name", "note"),
		Import: operations.Import[sqlFeedItem]().Fields("name", "note").MatchBy("name").Unique("note").
			AllowCreate().AllowApply().Authorize(func(context.Context) error { return nil }),
	})
	return api.Config{
		Resources: []flint.Registration{items},
		Journal:   audit.New(audit.Config{Prefix: "feed_audit_", Authorize: func(context.Context, audit.Entry) error { return nil }}),
		Publications: []api.Publication{{
			Name: sqlPublication, Resource: "feed-items", Path: "/feed",
			Authenticate: api.Bearer(panel.VerifyAdminToken), BindAccess: panel.BindResourceAccess,
			Authorize: func(ctx context.Context, _ api.Operation) error {
				if caller, ok := api.Current(ctx); ok && slices.Contains(caller.Scopes, sqlWriteScope) {
					return nil
				}
				return resource.ErrForbidden
			},
			Endpoints: []api.Endpoint{
				{Kind: api.ImportPreview, Fields: []string{"name", "note"}},
				{Kind: api.ImportApply, Fields: []string{"name", "note"}},
			},
		}},
	}
}
