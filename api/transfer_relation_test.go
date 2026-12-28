package api_test

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type articleLink struct {
	ID        int64
	Revision  int64
	Name      string
	ArticleID int64
	Article   *article `model:"belongs_to"`
}

func (articleLink) TableName() string { return "article_links" }

func importLinks(target flint.Resource[article]) api.Config {
	cfg := transferAPI()
	links := flint.Resource[articleLink]{
		Key: "links", Title: "Links", Concurrency: flint.Revision("revision"),
		Fields:    []flint.Field{fields.Text("name", "Name", fields.Editable())},
		Scope:     func(_ context.Context, q *model.Builder[articleLink]) *model.Builder[articleLink] { return q },
		Authorize: func(context.Context, resource.Operation, *articleLink) error { return nil },
		Relations: []flint.Relation[articleLink]{
			flint.BelongsTo[articleLink]("article", "Article", "article",
				func(_ context.Context, q *model.Builder[article]) *model.Builder[article] {
					return q.WhereEq("status", "draft")
				},
				func(row article) string { return row.Name }, fields.Editable()),
		},
		History: history.For[articleLink]().Fields("name"),
		Import: operations.Import[articleLink]().Fields("name", "article").MatchBy("name").
			ResolveBy("article", "articles", "name").AllowCreate().AllowApply().
			Authorize(func(context.Context) error { return nil }),
	}
	cfg.Resources = []flint.Registration{flint.Model(target), flint.Model(links)}
	cfg.Publications[0].Resource = links.Key
	cfg.Publications[0].Endpoints = []api.Endpoint{
		{Kind: api.ImportPreview, Fields: []string{"name", "article"}},
		{Kind: api.ImportApply, Fields: []string{"name", "article"}},
	}
	return cfg
}

func TestImportReauthorizesRelationLookup(t *testing.T) {
	t.Parallel()
	target := articles()
	deny := ""
	target.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if deny == "row" && op == resource.List && row != nil {
			return resource.ErrForbidden
		}
		return nil
	}
	target.AuthorizeFields = func(context.Context) (resource.FieldPolicy, error) {
		if deny == "schema" {
			return resource.AllFields().Hide("name"), nil
		}
		return resource.AllFields(), nil
	}
	lookups := 0
	target.AuthorizeRecordFields = func(ctx context.Context, _ article) (resource.FieldPolicy, error) {
		if db.InTransaction(ctx) {
			lookups++
		}
		if deny == "field" || deny == "lock" && lookups > 1 {
			return resource.AllFields().Hide("name"), nil
		}
		return resource.AllFields(), nil
	}
	app := transferApp(t, importLinks(target))
	if _, err := db.Exec(app.Context(), `CREATE TABLE article_links (
		id INTEGER PRIMARY KEY, name TEXT UNIQUE, article_id INTEGER, revision INTEGER
	)`); err != nil {
		t.Fatal(err)
	}
	alice := app.WithToken("alice")
	form := url.Values{"format": {"csv"}}
	file := transferFile("name,article\nDraft,Sketch\n")
	for _, reason := range []string{"row", "schema", "field"} {
		deny = reason
		alice.Upload(previewPath, form, file).AssertOK().AssertJSONPath("invalid", 1).
			AssertJSONMissingPath("confirmation").AssertDontSee("Sketch")
	}
	deny = ""
	form.Set("confirmation", confirmation(alice.Upload(previewPath, form, file)))
	deny, lookups = "lock", 0
	alice.Upload(applyPath, form, file).AssertConflict()
	app.AssertDatabaseEmpty("article_links")
	deny = ""
	alice.Upload(applyPath, form, file).AssertOK().AssertJSONPath("created", 1)
	app.AssertDatabaseHas("article_links", db.Values{"name": "Draft", "article_id": 2})
	deny = "field"
	alice.Upload(applyPath, form, file).AssertForbidden()
	deny = ""
	alice.Upload(applyPath, form, file).AssertOK()
	// Another visible record can acquire exactly the same lookup label
	// after the original article leaves this publication's scope.
	if _, err := db.Exec(app.Context(), "UPDATE articles SET name = 'Moved', owner = 'bob' WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(app.Context(), "UPDATE articles SET name = 'Sketch' WHERE id = 4"); err != nil {
		t.Fatal(err)
	}
	alice.Upload(applyPath, form, file).AssertForbidden().AssertJSONMissingPath("created")
	app.AssertDatabaseHas("article_links", db.Values{"name": "Draft", "article_id": 2})
}

func TestExportRowPolicyCannotWaitOnItsOwnCursor(t *testing.T) {
	t.Parallel()
	cfg := transferAPI()
	res := transferResource()
	var nested error
	res.Authorize = func(ctx context.Context, op resource.Operation, row *article) error {
		if op == resource.Export && row != nil {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_, nested = db.Exec(ctx, "SELECT 1")
			return nested
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	alice := transferApp(t, cfg).WithToken("alice")
	alice.PostJSON(exportPath, map[string]string{"format": "csv"}).AssertInternalServerError().
		AssertHeaderMissing("Content-Disposition").AssertDontSee("Atlas")
	if !errors.Is(nested, db.ErrCursorOpen) {
		t.Fatalf("expected a closed failure for SQL within the cursor, got %v", nested)
	}
}
