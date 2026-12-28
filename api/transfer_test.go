package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

const (
	previewPath = "/api/workspace/-/import-preview"
	applyPath   = "/api/workspace/-/import-apply"
	exportPath  = "/api/workspace/-/export"
)

func transferResource() flint.Resource[article] {
	res := articles()
	allow := func(context.Context) error { return nil }
	res.Import = operations.Import[article]().Fields("name", "note", "budget").MatchBy("name").
		AllowCreate().AllowUpdate().AllowApply().Limits(4, 16<<10).Authorize(allow)
	res.Export = operations.Export[article]().Fields("name", "note", "budget").Formats(excel.CSV, excel.XLSX).
		Limits(5, 16<<10).Authorize(allow)
	res.History = history.For[article]().Fields("name", "note", "budget")
	return res
}

func transferAPI() api.Config {
	fields := []string{"name", "note"}
	return api.Config{
		Resources: []flint.Registration{flint.Model(transferResource())},
		Journal: audit.New(audit.Config{
			Prefix: "api_audit_", Authorize: func(context.Context, audit.Entry) error { return nil },
		}),
		Publications: []api.Publication{{
			Name: "workspace", Resource: "articles", Path: "/workspace",
			Endpoints: []api.Endpoint{
				{Kind: api.ImportPreview, Fields: fields},
				{Kind: api.ImportApply, Fields: fields},
				{Kind: api.Export, Fields: []string{"name", "note", "budget"}},
			},
			Authenticate: func(r *web.Request) (api.Identity, error) {
				identity, err := authenticate(r)
				identity.CredentialID = api.BearerID(r.BearerToken())
				return identity, err
			},
			Authorize: authorize,
		}},
	}
}

func transferApp(t *testing.T, cfg api.Config) *laraveltest.Client {
	t.Helper()
	app := newApp(t, cfg)
	if _, err := db.Exec(app.Context(), "CREATE UNIQUE INDEX article_match ON articles(owner, name)"); err != nil {
		t.Fatal(err)
	}
	for _, m := range append(cfg.Journal.Migrations(), operations.ImportMigrations("")...) {
		if err := m.Run(app.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func transferFile(data string) webtest.File {
	return webtest.File{Field: "file", Name: "data.csv", Content: []byte(data)}
}

func confirmation(res *webtest.Response) string {
	return res.AssertOK().AssertHeader("Cache-Control", "private, no-store").
		AssertJSONPath("ready", true).AssertJSONMissingPath("rows").
		JSON[operations.ImportPreview]().Confirmation
}

func TestTransferContract(t *testing.T) {
	t.Parallel()
	for _, change := range []func(*api.Config){
		func(c *api.Config) { c.Journal = nil },
		func(c *api.Config) { c.Resources[0] = flint.Model(articles()) },
		func(c *api.Config) { c.Publications[0].Endpoints = c.Publications[0].Endpoints[1:] },
		func(c *api.Config) { c.Publications[0].Endpoints[1].Fields = []string{"name"} },
		func(c *api.Config) { c.Publications[0].Endpoints[0].Fields = []string{"note"} },
		func(c *api.Config) { c.Publications[0].Endpoints[0].Fields = []string{"name", "owner"} },
		func(c *api.Config) { c.Publications[0].Endpoints[2].Fields = []string{"status"} },
		func(c *api.Config) { c.Publications[0].Guest = []api.Operation{api.ImportPreview} },
		func(c *api.Config) { c.Publications[0].Endpoints[2].Key = "all" },
	} {
		cfg := transferAPI()
		change(&cfg)
		if _, err := api.New(cfg); err == nil {
			t.Fatalf("accepted invalid transfer declaration %+v", cfg.Publications[0])
		}
	}
}

func TestImportPreviewOnly(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	cfg.Publications[0].Endpoints = cfg.Publications[0].Endpoints[:1]
	cfg.Journal = nil
	alice := newApp(t, cfg).WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nDraft,private\n")
	alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("create", 1).AssertJSONMissingPath("confirmation").
		AssertDontSee("private")
	alice.Upload(applyPath, form, file).AssertNotFound()
	alice.PostJSON(exportPath, map[string]string{"format": "csv"}).AssertNotFound()
}

func TestImportApplyReplayAndRevocation(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	rules := &api.Restrictions{}
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) { return rules, nil }
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}, "mapping": {`{"name":1,"note":2}`}}
	file := transferFile("Title,Text\nSketch,updated\nDraft,new\n")
	app.Upload(previewPath, form, file).AssertUnauthorized()
	proof := confirmation(alice.Upload(previewPath, form, file).AssertJSONPath("create", 1).AssertJSONPath("update", 1).
		AssertDontSee("Sketch").AssertDontSee("updated"))
	form.Set("confirmation", proof)
	rules.Fields = map[api.Operation][]string{api.ImportApply: {"name"}}
	alice.Upload(applyPath, form, file).AssertUnprocessable()
	rules.Fields = map[api.Operation][]string{api.ImportApply: {"note"}}
	alice.Upload(applyPath, form, file).AssertForbidden()
	rules.Fields = nil
	alice.Upload(applyPath, form, transferFile("Title,Text\nSketch,edited\nDraft,new\n")).AssertConflict()
	form.Set("mapping", `{"name":2,"note":1}`)
	alice.Upload(applyPath, form, file).AssertConflict()
	form.Set("mapping", `{"name":1,"note":2}`)
	for range 2 {
		alice.Upload(applyPath, form, file).AssertOK().AssertExactJSON(map[string]int{
			"total": 2, "created": 1, "updated": 1, "unchanged": 0,
		})
	}
	for _, name := range []string{"Sketch", "Draft"} {
		if _, err := db.Exec(app.Context(), "UPDATE articles SET status = 'active' WHERE name = ?", name); err != nil {
			t.Fatal(err)
		}
		alice.Upload(applyPath, form, file).AssertForbidden().AssertJSONMissingPath("updated")
		if _, err := db.Exec(app.Context(), "UPDATE articles SET status = 'draft' WHERE name = ?", name); err != nil {
			t.Fatal(err)
		}
		alice.Upload(applyPath, form, file).AssertOK()
	}
	rules.Disabled = true
	alice.Upload(applyPath, form, file).AssertForbidden()
	page, err := cfg.Journal.List(app.Context(), audit.Filter{})
	if err != nil || len(page.Entries) != 2 || page.Entries[0].Source != audit.API || page.Entries[0].Actor.Subject != "alice" {
		t.Fatalf("expected exactly one audited write per row, got %+v, %v", page, err)
	}
	app.AssertDatabaseHas("articles", db.Values{"name": "Sketch", "owner": "alice", "revision": 2, "note": "updated"})
	app.AssertDatabaseHas("articles", db.Values{"name": "Draft", "owner": "alice", "revision": 1, "note": "new"})
}

func TestImportConfirmationOwner(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	id := api.Identity{Principal: flint.Principal{Namespace: "users", Subject: "alice"}, ApplicationID: "app", CredentialID: "cred"}
	p := &cfg.Publications[0]
	p.Authenticate = func(*web.Request) (api.Identity, error) { return id, nil }
	p.Authorize = func(ctx context.Context, _ api.Operation) error {
		if !api.RequiresFreshDecision(ctx) {
			t.Fatal("private import used a cached decision")
		}
		return nil
	}
	p.Guest = []api.Operation{api.ImportPreview, api.ImportApply}
	guest := "one"
	p.GuestID = func(*web.Request) (string, error) { return guest, nil }
	other := *p
	other.Name, other.Path = "other", "/other"
	cfg.Publications = append(cfg.Publications, other)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	file := transferFile("name,note\nDraft,internal\n")
	form := url.Values{"format": {"csv"}}
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	alice.Upload("/api/other/-/import-apply", form, file).AssertConflict()
	app.Upload(applyPath, form, file).AssertConflict()
	id.ApplicationID = "other"
	alice.Upload(applyPath, form, file).AssertConflict()
	id.ApplicationID, id.Principal.Subject = "app", "bob"
	alice.Upload(applyPath, form, file).AssertConflict()
	id.Principal.Subject, id.CredentialID = "alice", "other"
	alice.Upload(applyPath, form, file).AssertConflict()
	id.CredentialID = ""
	alice.Upload(applyPath, form, file).AssertForbidden()
	form.Del("confirmation")
	form.Set("confirmation", confirmation(app.Upload(previewPath, form, file)))
	guest = "two"
	app.Upload(applyPath, form, file).AssertConflict()
	guest = ""
	app.Upload(applyPath, form, file).AssertForbidden()
	guest = "one"
	app.Upload(applyPath, form, file).AssertOK().AssertJSONPath("created", 1)
	app.AssertDatabaseHas("articles", db.Values{"name": "Draft", "owner": "incoming"})
	app.AssertDatabaseMissing("articles", db.Values{"name": "Draft", "owner": "alice"})
}

func TestTransferRoundTrip(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{Fields: map[api.Operation][]string{
			api.ImportPreview: {"name"}, api.ImportApply: {"name"}, api.Export: {"name"},
		}}, nil
	}
	alice := transferApp(t, cfg).WithToken("alice")
	for _, format := range []string{"csv", "xlsx"} {
		res := alice.PostJSON(exportPath, map[string]string{"format": format}).AssertOK().AssertDownload("articles."+format).
			AssertHeader("Cache-Control", "private, no-store").AssertHeader("X-Flint-Export-Rows", "3")
		file := webtest.File{Field: "file", Name: "data." + format, Content: []byte(res.Body)}
		form := url.Values{"format": {format}}
		form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file).
			AssertJSONPath("update", 3).AssertJSONMissingPath("mapping.note")))
		alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("unchanged", 3)
	}
	alice.PostJSON(exportPath, map[string]any{"format": "csv", "fields": []string{"note"}}).AssertForbidden()
}

func TestImportValidationAndLimits(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.AuthorizeEdit = func(_ context.Context, row article) error {
		if row.Name == "Sketch" {
			return &resource.ValidationError{Fields: map[string]string{"note": "sensitive validation detail"}}
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nSketch,text\nAtlas,hidden\n")
	alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("invalid", 2).AssertJSONMissingPath("confirmation").
		AssertDontSee("sensitive").AssertDontSee("Sketch").AssertDontSee("hidden").AssertDontSee("sealed")
	alice.Upload(previewPath, url.Values{"format": {"csv"}, "mapping": {`{"name":1,"budget":2}`}}, file).AssertUnprocessable()
	alice.Upload(previewPath, form, transferFile("name,note\n"+strings.Repeat("A,B\n", 5))).
		AssertStatus(http.StatusRequestEntityTooLarge)
	alice.Upload(previewPath, form, transferFile(strings.Repeat("x", 17<<10))).AssertStatus(http.StatusRequestEntityTooLarge)
	alice.Upload(previewPath, form, file, file).AssertStatus(http.StatusRequestEntityTooLarge)
	alice.Upload(applyPath, form, file).AssertUnprocessable()
	file = transferFile("name,note\nFirst,test\nRollback,private\n")
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	alice.Upload(applyPath, form, file).AssertStatus(http.StatusInternalServerError).
		AssertDontSee("hook failure").AssertDontSee("private")
	app.AssertDatabaseMissing("articles", db.Values{"name": "First"})
}

func TestExportFieldsAndScope(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	p := &cfg.Publications[0]
	p.Endpoints = p.Endpoints[2:]
	p.Respond = func(context.Context, api.Operation, int, any) *web.Response { return web.Text("unexpected formatter") }
	deny := false
	res := transferResource()
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if deny && op == resource.List && row != nil && row.ID == 4 {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	body := map[string]string{"format": "csv"}
	alice.PostJSON(exportPath, body).AssertOK().AssertDownload("articles.csv").
		AssertHeader("Content-Type", "text/csv; charset=utf-8").
		AssertSee("name,note").AssertSee("Atlas").AssertSee("review me").AssertDontSee("Beacon").
		AssertDontSee("sealed note").AssertDontSee("budget")
	alice.PostJSON(exportPath, map[string]string{"format": "pdf"}).AssertBadRequest()
	for _, fields := range []any{nil, []string{}, []string{"name", "name"}} {
		alice.PostJSON(exportPath, map[string]any{"format": "csv", "fields": fields}).AssertBadRequest().
			AssertHeaderMissing("Content-Disposition")
	}
	alice.PostJSON(exportPath, map[string]any{"format": "csv", "fields": []string{"budget"}}).AssertForbidden()
	alice.PostJSON(exportPath, map[string]any{"format": "csv", "ids": []string{"1"}}).AssertBadRequest()
	deny = true
	alice.PostJSON(exportPath, body).AssertForbidden().AssertDontSee("Atlas").AssertHeaderMissing("Content-Disposition")
}

func TestExportLimit(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Export.Limits(1, 1<<20)
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	alice.PostJSON(exportPath, map[string]string{"format": "csv"}).AssertUnprocessable().
		AssertDontSee("Atlas").AssertHeaderMissing("Content-Disposition")
}

func TestImportAuthorizesCreateCandidate(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	deny := true
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if deny && op == resource.Create && row != nil && row.Owner == "alice" {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note,owner,budget\nDraft,New,bob,secret\n")
	alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("invalid", 1).
		AssertJSONMissingPath("confirmation").AssertJSONMissingPath("mapping.owner").AssertDontSee("secret")
	deny = false
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	deny = true
	alice.Upload(applyPath, form, file).AssertForbidden()
	app.AssertDatabaseMissing("articles", db.Values{"name": "Draft"})
	deny = false
	alice.Upload(applyPath, form, file).AssertOK()
	app.AssertDatabaseHas("articles", db.Values{"name": "Draft", "owner": "alice", "budget": ""})
	deny = true
	alice.Upload(applyPath, form, file).AssertForbidden()
}

func TestImportCreateFieldPolicy(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	deny := true
	res.AuthorizeRecordFields = func(_ context.Context, row article) (resource.FieldPolicy, error) {
		if deny && row.Owner == "alice" {
			return resource.AllFields().DenyCreate("note"), nil
		}
		return resource.AllFields(), nil
	}
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nDraft,New\n")
	alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("invalid", 1).AssertJSONMissingPath("confirmation")
	deny = false
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	deny = true
	alice.Upload(applyPath, form, file).AssertForbidden()
	app.AssertDatabaseMissing("articles", db.Values{"name": "Draft"})
}

func TestImportReplayKeepsReadOnlyMatch(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	lockNote := false
	res.AuthorizeRecordFields = func(context.Context, article) (resource.FieldPolicy, error) {
		policy := resource.AllFields().ReadOnly("name")
		if lockNote {
			policy = policy.DenyUpdate("note")
		}
		return policy, nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nSketch,updated\n")
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	for range 2 {
		alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("updated", 1)
	}
	lockNote = true
	alice.Upload(applyPath, form, file).AssertForbidden()
}

func TestImportUnchangedFieldsRequireVisibility(t *testing.T) {
	t.Parallel()
	app := transferApp(t, transferAPI())
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	for _, value := range []string{"sealed note", "different"} {
		alice.Upload(previewPath, form, transferFile("name,note\nAtlas,"+value+"\n")).
			AssertOK().AssertJSONPath("invalid", 1).AssertJSONMissingPath("confirmation")
	}
}

func TestImportReplayRechecksUnchangedFields(t *testing.T) {
	t.Parallel()
	app := transferApp(t, transferAPI())
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nSketch,review me\n")
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	for range 2 {
		alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("unchanged", 1)
	}
	if _, err := db.Exec(app.Context(), "UPDATE articles SET status='active' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	alice.Upload(applyPath, form, file).AssertForbidden().AssertJSONMissingPath("unchanged")
}

func TestTransferWithLaravelPersonalToken(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	user := sessionUser{ID: 1, Email: "user@example.test"}
	cfg.Publications[0].Authenticate = api.LaravelToken
	cfg.Publications[0].Authorize = func(ctx context.Context, _ api.Operation) error {
		if auth.ID(ctx) == user.AuthIdentifier() && auth.TokenCan(ctx, "import") {
			return nil
		}
		return resource.ErrForbidden
	}
	app := statefulServer(t, user, cfg)
	ctx := app.Context()
	if _, err := db.Exec(ctx, "CREATE UNIQUE INDEX article_match ON articles(owner, name)"); err != nil {
		t.Fatal(err)
	}
	for _, m := range append(cfg.Journal.Migrations(), operations.ImportMigrations("")...) {
		if err := m.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	token, err := auth.CreateToken(ctx, &user, "spreadsheet", auth.WithScopes("import"))
	if err != nil {
		t.Fatal(err)
	}
	client := app.WithToken(token.PlainText())
	file := transferFile("name,note\nIncoming,shipment\n")
	form := url.Values{"format": {"csv"}}
	form.Set("confirmation", confirmation(client.Upload(previewPath, form, file)))
	client.Upload(applyPath, form, file).AssertOK().AssertJSONPath("created", 1)
	if err := token.Token.Revoke(ctx); err != nil {
		t.Fatal(err)
	}
	client.Upload(applyPath, form, file).AssertUnauthorized().AssertJSONMissingPath("created")
}

func TestImportUniqueSkipsUnrelatedRowsAcrossBatches(t *testing.T) {
	t.Parallel()
	const rows = 65 // Cross the 64-row file batch boundary.
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("name", "note").Limits(rows, 16<<10)
	res.AuthorizeRecordFields = nil
	checks := make(map[string]int)
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		// Only the original articles are untouched by writes and receipt checks.
		if op == resource.List && row != nil && row.ID >= 1 && row.ID <= 4 {
			checks[row.Name]++
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	var csv strings.Builder
	_, _ = csv.WriteString("name,note\n")
	for i := range rows {
		fmt.Fprintf(&csv, "Incoming %d,Note %d\n", i, i)
	}
	file := transferFile(csv.String())
	form := url.Values{"format": {"csv"}}
	assertNoUnrelatedReads := func(phase string) {
		t.Helper()
		if len(checks) != 0 {
			t.Errorf("%s: unnecessary list checks for unrelated articles: %v", phase, checks)
		}
		clear(checks)
	}
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file).AssertJSONPath("create", rows)))
	assertNoUnrelatedReads("preview")
	for _, phase := range []string{"apply", "replay"} {
		alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("created", rows)
		assertNoUnrelatedReads(phase)
	}
}

func TestImportUniqueAuthorizesMatchedValuesAndReceiptRows(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("name", "note")
	deny, target := "field", "Atlas"
	res.AuthorizeRecordFields = func(_ context.Context, row article) (resource.FieldPolicy, error) {
		if deny == "field" && row.Name == target {
			return resource.AllFields().Hide("note"), nil
		}
		return resource.AllFields(), nil
	}
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if deny == "row" && op == resource.List && row != nil && row.Name == target {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	duplicate := transferFile("name,note\nIncoming,sealed note\n")
	fresh := transferFile("name,note\nIncoming,original\n")
	for _, reason := range []string{"field", "row"} {
		deny = reason
		alice.Upload(previewPath, form, duplicate).AssertForbidden().AssertJSONMissingPath("conflicts").
			AssertJSONMissingPath("confirmation").AssertDontSee("sealed")
		alice.Upload(previewPath, form, fresh).AssertOK().AssertJSONPath("create", 1).AssertJSONPath("conflicts", 0)
	}
	deny = ""
	alice.Upload(previewPath, form, duplicate).AssertOK().AssertJSONPath("conflicts", 1).AssertJSONMissingPath("confirmation")
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, fresh)))
	deny, target = "field", "Incoming"
	alice.Upload(applyPath, form, fresh).AssertForbidden()
	app.AssertDatabaseMissing("articles", db.Values{"name": "Incoming"})
	// A restriction on another article must not prevent the write or replay.
	target = "Atlas"
	alice.Upload(applyPath, form, fresh).AssertOK().AssertJSONPath("created", 1)
	alice.Upload(applyPath, form, fresh).AssertOK().AssertJSONPath("created", 1)
	target = "Incoming"
	for _, reason := range []string{"row", "field"} {
		deny = reason
		alice.Upload(applyPath, form, fresh).AssertForbidden().AssertJSONMissingPath("created")
	}
}

func TestImportUniqueHostCanDenyAllComparisons(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("note")
	res.AuthorizeFields = func(context.Context) (resource.FieldPolicy, error) {
		return resource.AllFields().Hide("note"), nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	for _, note := range []string{"sealed note", "original"} {
		file := transferFile("name,note\nIncoming," + note + "\n")
		alice.Upload(previewPath, url.Values{"format": {"csv"}}, file).
			AssertForbidden().AssertJSONMissingPath("conflicts").AssertJSONMissingPath("confirmation").AssertDontSee(note)
	}
}

func TestImportUniqueResolverRechecksCandidatesBeforeWriting(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	calls := 0
	res.Import = res.Import.Unique("note").UniqueResolver(func(ctx context.Context, key string, values []any) ([]string, error) {
		calls++
		if key != "note" || len(values) != 1 || values[0] != "sealed note" ||
			api.PublicationName(ctx) != "workspace" || owner(ctx) != "alice" || db.InTransaction(ctx) != (calls > 1) {
			t.Errorf("unexpected lookup %d for %s, %v, tx=%t", calls, key, values, db.InTransaction(ctx))
		}
		if calls == 2 {
			// The index now returns an article whose note Alice cannot read.
			return []string{"1"}, nil
		}
		// 2 has a different value. 3 has the same value but belongs to Bob.
		return []string{"2", "3"}, nil
	})
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nIncoming,sealed note\n")
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file).AssertJSONPath("create", 1)))
	alice.Upload(applyPath, form, file).AssertForbidden().AssertJSONMissingPath("created").AssertDontSee("sealed")
	app.AssertDatabaseMissing("articles", db.Values{"name": "Incoming"})
	for range 2 {
		alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("created", 1)
	}
	if calls != 3 {
		t.Fatalf("got %d lookups, want preview, denied apply and successful retry only", calls)
	}
}

func TestImportUniqueKeepsDeniedMatchPrivate(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("name")
	res.AuthorizeRecordFields = func(_ context.Context, row article) (resource.FieldPolicy, error) {
		if row.Name == "Atlas" {
			return resource.AllFields().Hide("name"), nil
		}
		return resource.AllFields(), nil
	}
	cfg.Resources[0] = flint.Model(res)
	client := transferApp(t, cfg).WithToken("alice")
	form := url.Values{"format": {"csv"}}
	client.Upload(previewPath, form, transferFile("name,note\nAtlas,test\n")).
		AssertOK().AssertJSONPath("invalid", 1).AssertJSONPath("conflicts", 0).AssertJSONMissingPath("confirmation").
		AssertDontSee("Atlas").AssertDontSee("sealed")
	client.Upload(previewPath, form, transferFile("name,note\nIncoming,test\n")).
		AssertOK().AssertJSONPath("create", 1).AssertJSONPath("conflicts", 0)
}

func TestImportUniqueComparesOnlyAuthorizedSnapshots(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("note")
	ready, inserted := false, false
	res.Authorize = func(ctx context.Context, op resource.Operation, row *article) error {
		if op != resource.List || row == nil {
			return nil
		}
		if row.Name == "Later" {
			return resource.ErrForbidden
		}
		// The second candidate marks the end of the match checks. The
		// next visit to Sketch checks the snapshot for Unique("note").
		if row.Name == "Incoming" {
			ready = true
		}
		if ready && !inserted && row.Name == "Sketch" {
			inserted = true
			_, err := db.Exec(ctx, "INSERT INTO articles VALUES (100, 'Later', 'alice', 'draft', 'private', 'budget', 1)")
			return err
		}
		return nil
	}
	res.AuthorizeRecordFields = nil
	cfg.Resources[0] = flint.Model(res)
	client := transferApp(t, cfg).WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nSketch,review me\nIncoming,private\n")
	form.Set("confirmation", confirmation(client.Upload(previewPath, form, file).AssertJSONPath("conflicts", 0)))
	if !inserted || form.Get("confirmation") == "" {
		t.Fatal("expected a clean comparison of the original page")
	}
	client.Upload(applyPath, form, file).AssertForbidden()
}

func TestImportUniqueScopeNarrowsOnlyLookup(t *testing.T) {
	t.Parallel()
	for _, custom := range []bool{false, true} {
		cfg := transferAPI()
		res := transferResource()
		res.Import.Unique("note").UniqueScope(func(_ context.Context, q *model.Builder[article]) *model.Builder[article] {
			// The OR must not include another owner's record or unrelated names.
			return q.WhereEq("id", 2).OrWhere("id", "=", 3)
		})
		if custom {
			res.Import.UniqueResolver(func(context.Context, string, []any) ([]string, error) {
				return []string{"1", "2", "3"}, nil
			})
		}
		cfg.Resources[0] = flint.Model(res)
		alice := transferApp(t, cfg).WithToken("alice")
		form := url.Values{"format": {"csv"}}
		// The values are present on ID 1 (outside UniqueScope) and ID 3 (outside Resource.Scope).
		alice.Upload(previewPath, form, transferFile("name,note\nIncoming,sealed note\n")).
			AssertOK().AssertJSONPath("create", 1).AssertJSONPath("conflicts", 0)
		alice.Upload(previewPath, form, transferFile("name,note\nIncoming,review me\n")).
			AssertOK().AssertJSONPath("conflicts", 1).AssertJSONMissingPath("confirmation")
		// Matching an update by name still uses the original resource scope.
		alice.Upload(previewPath, form, transferFile("name,note\nOutline,changed\n")).
			AssertOK().AssertJSONPath("update", 1)
	}
}

func TestImportResolverContract(t *testing.T) {
	t.Parallel()
	for _, resolver := range []bool{true, false} {
		cfg := transferAPI()
		res := transferResource()
		if resolver {
			res.Import.UniqueResolver(func(context.Context, string, []any) ([]string, error) { return []string{"invalid-id"}, nil })
		} else {
			res.Import.UniqueScope(func(_ context.Context, q *model.Builder[article]) *model.Builder[article] { return q })
		}
		cfg.Resources[0] = flint.Model(res)
		if _, err := api.New(cfg); err == nil {
			t.Fatal("accepted a lookup without unique fields")
		}

		res.Import.Unique("note")
		cfg.Resources[0] = flint.Model(res)
		alice := transferApp(t, cfg).WithToken("alice")
		response := alice.Upload(previewPath, url.Values{"format": {"csv"}}, transferFile("name,note\nIncoming,new value\n"))
		if resolver {
			response.AssertInternalServerError().AssertDontSee("invalid-id").AssertJSONMissingPath("confirmation")
		} else {
			response.AssertOK().AssertJSONPath("create", 1)
		}
	}
}

func TestImportUniqueRechecksNewConflictOnApply(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	res.Import = res.Import.Unique("note")
	cfg.Resources[0] = flint.Model(res)
	app := transferApp(t, cfg)
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,note\nIncoming,available\nAnother,different\n")
	proof := confirmation(alice.Upload(previewPath, form, file).AssertJSONPath("create", 2).AssertJSONPath("conflicts", 0))
	if _, err := db.Exec(app.Context(), "UPDATE articles SET note = 'available' WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("conflicts", 1).
		AssertJSONPath("create", 1).AssertJSONMissingPath("confirmation")
	form.Set("confirmation", proof)
	alice.Upload(applyPath, form, file).AssertConflict().AssertJSONMissingPath("created")
	for _, name := range []string{"Incoming", "Another"} {
		app.AssertDatabaseMissing("articles", db.Values{"name": name})
	}
}
