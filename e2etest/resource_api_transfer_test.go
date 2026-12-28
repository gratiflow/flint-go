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
	panel := flint.New(flint.Config{Authorize: func(_ context.Context, principal flint.Principal) error {
		if principal.Namespace != "flint-admin" {
			return resource.ErrForbidden
		}
		return nil
	}}, adminauth.Module(), flint.Settings(), apitokens.IndependentModule(apitokens.Config{
		Scopes:     []apitokens.Scope{{Key: sqlWriteScope}},
		Management: &apitokens.ManagementConfig{Authorize: func(context.Context, apitokens.Action) error { return nil }},
	}))
	options := appearanceAppOptions(t, panel, policyPrefix)
	cfg := sqlImportConfig(panel)
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	options.Packages = append(options.Packages, server)
	options.Migrations = append(options.Migrations, cfg.Journal.Migrations()...)
	options.Migrations = append(options.Migrations, operations.ImportMigrations(policyPrefix)...)
	app := startPolicyBrowser(t, options, false)
	if _, err = db.Exec(app.Context(), `CREATE TABLE resource_api_feed_items (
		id INTEGER PRIMARY KEY, name TEXT UNIQUE, note TEXT, revision INTEGER
	)`); err != nil {
		t.Fatal(err)
	}
	browser := app.Client.WithoutRedirects()
	cookie := loginForCookie(t, browser)
	csrf := sendAdminCookieRequest(t, browser, http.MethodGet, sqlPersonalTokens, nil, cookie).AssertOK().Request.Session().Token()
	token := issueSQLFeedToken(t, app, cookie, csrf, "Importer", sqlWriteScope)
	client := app.WithToken(token.Token)
	form := url.Values{"format": {"csv"}}
	file := webtest.File{Field: "file", Name: "feed.csv", Content: []byte("name,note\nDraft,order\n")}
	preview := client.Upload(sqlFeedPath+"/-/import-preview", form, file).AssertOK().AssertJSONPath("create", 1)
	form.Set("confirmation", preview.JSON[operations.ImportPreview]().Confirmation)
	for range 2 {
		client.Upload(sqlFeedPath+"/-/import-apply", form, file).AssertOK().AssertJSONPath("created", 1)
	}
	app.AssertDatabaseHas("resource_api_feed_items", db.Values{"name": "Draft", "note": "order"})
	app.AssertDatabaseCount(policyPrefix+"import_results", 1)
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
		Import: operations.Import[sqlFeedItem]().Fields("name", "note").MatchBy("name").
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
