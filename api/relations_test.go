package api_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type library struct {
	Revision int64
	ID       string
	Name     string
	Articles []article `model:"has_many,foreign_key=owner"`
	Saved    []article `model:"belongs_to_many,table=reading_list,parent_column=library_id,related_column=article_id"`
}

func (library) TableName() string { return "libraries" }

const (
	libraryURL    = "/api/libraries/alice/-/"
	relatedList   = libraryURL + "relation-list.articles"
	relatedCreate = libraryURL + "relation-create.articles"
	relatedUpdate = libraryURL + "relation-update.articles/"
)

func libraryAPI() api.Config {
	child := articles()
	child.Scope = func(_ context.Context, q *model.Builder[article]) *model.Builder[article] {
		return q.WhereNe("id", 4)
	}
	child.BeforeSave = nil
	child.Fields[2] = fields.Text("owner", "Owner", fields.Editable(), fields.Required())
	tab := flint.Related[library, article]("articles", "articles").
		Columns("id", "name", "note", "budget").AllowCreate().AllowEdit()
	cfg := libraryConfig(child, tab)
	cfg.Publications[0].Endpoints = []api.Endpoint{
		{Kind: api.RelationList, Key: "articles", Fields: []string{"id", "name", "budget", "note"}},
		{Kind: api.RelationCreate, Key: "articles", Fields: []string{"name"}},
		{Kind: api.RelationUpdate, Key: "articles", Fields: []string{"name", "note", "budget"}},
	}
	return cfg
}

func libraryConfig(child flint.Resource[article], tab flint.RelationManager[library]) api.Config {
	parent := flint.Resource[library]{
		Key: "libraries", Title: "Libraries", Concurrency: flint.Revision("revision"),
		Fields: []flint.Field{fields.Text("name", "Name", fields.Editable())},
		Scope: func(_ context.Context, q *model.Builder[library]) *model.Builder[library] {
			return q.WhereNe("id", "hidden")
		},
		Authorize: func(_ context.Context, op resource.Operation, row *library) error {
			if row != nil && (row.ID == "denied" || row.ID == "bob" && op == resource.Update) {
				return resource.ErrForbidden
			}
			return nil
		},
		RelationManagers: []flint.RelationManager[library]{tab},
	}
	return api.Config{
		Resources: []flint.Registration{flint.Model(parent), flint.Model(child)},
		Publications: []api.Publication{{
			Name: "workspace", Path: "/libraries", Resource: "libraries",
			Authenticate: authenticate, Authorize: authorize,
		}},
	}
}

func libraryApp(t *testing.T, cfg api.Config) *laraveltest.Client {
	t.Helper()
	return libraryAppWithQueries(t, cfg, nil)
}

func libraryAppWithQueries(t *testing.T, cfg api.Config, listener db.Listener) *laraveltest.Client {
	t.Helper()
	app := newAppWithHooks(t, cfg, nil, listener)
	for _, sql := range []string{
		"CREATE TABLE libraries (id TEXT PRIMARY KEY, name TEXT, revision INTEGER DEFAULT 9)",
		"INSERT INTO libraries (id, name) VALUES ('alice','A'), ('bob','B'), ('hidden','C'), ('denied','D')",
		"UPDATE articles SET revision = 3 WHERE id = 2",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestRelationListProjectsScopedRowsAndRevisions(t *testing.T) {
	t.Parallel()
	var reads queryReads
	app := libraryAppWithQueries(t, libraryAPI(), reads.listen)
	app.GetJSON(relatedList).AssertUnauthorized()
	alice := app.WithToken("alice")
	alice.GetJSON("/api/articles").AssertNotFound()
	reads = nil
	alice.GetJSON(relatedList).AssertOK().AssertExactJSON(map[string]any{
		"items":     []map[string]string{{"id": "1", "name": "Atlas"}, {"id": "2", "name": "Sketch", "note": "review me"}},
		"revisions": []string{"1", "3"}, "page": 1, "pageSize": 25, "hasNext": false,
	})
	reads.check(t, relatedList, 2) // Parent and one page of related rows.
	alice.GetJSON(relatedList+"?pageSize=1").AssertOK().AssertJSONPath("hasNext", true).
		AssertJSONCount("items", 1).AssertJSONCount("revisions", 1).AssertJSONPath("revisions.0", "1")
	reads.check(t, relatedList, 2)
	alice.GetJSON(relatedList + "?fields=name&pageSize=1&page=2").AssertOK().AssertExactJSON(map[string]any{
		"items": []map[string]string{{"name": "Sketch"}}, "revisions": []string{"3"}, "page": 2, "pageSize": 1, "hasNext": false,
	})
	reads.check(t, relatedList, 2)
	for _, option := range []string{
		"fields=note", "fields=budget&page=3", "fields=owner", "sort=name", "search=Atlas", "pageSize=26", "page=101",
	} {
		alice.GetJSON(relatedList + "?" + option).AssertBadRequest()
	}
	alice.GetJSON("/api/libraries/hidden/-/relation-list.articles").AssertNotFound()
	alice.GetJSON("/api/libraries/denied/-/relation-list.articles").AssertForbidden()
	alice.GetJSON("/api/libraries/bob/-/relation-list.articles").AssertOK().AssertJSONCount("items", 1).AssertSee("Beacon")
}

func TestRelationWritesKeepParentAndChildRevision(t *testing.T) {
	t.Parallel()
	app := libraryApp(t, libraryAPI())
	alice := app.WithToken("alice")
	create := map[string]any{"values": map[string]string{"name": "Added"}}
	alice.PostJSON("/api/libraries/bob/-/relation-create.articles", create).AssertForbidden()
	alice.PostJSON(relatedCreate, map[string]any{"values": map[string]string{"name": "Move", "owner": "bob"}}).AssertUnprocessable()
	alice.PostJSON(relatedCreate, create).AssertCreated().AssertExactJSON(map[string]string{"id": "5", "revision": "1"})
	added, err := model.Query[article]().Find(app.Context(), 5)
	if err != nil || added.Owner != "alice" || added.Name != "Added" {
		t.Fatalf("created article = %+v, %v", added, err)
	}
	change := func(key, value, version string) map[string]any {
		return map[string]any{"values": map[string]string{key: value}, "revision": version}
	}
	alice.PatchJSON(relatedUpdate+"2", create).AssertBadRequest()
	alice.PatchJSON(relatedUpdate+"3", change("name", "Other", "1")).AssertNotFound()
	alice.PatchJSON(relatedUpdate+"4", change("name", "Hidden", "1")).AssertNotFound()
	alice.PatchJSON(relatedUpdate+"1", change("owner", "bob", "1")).AssertUnprocessable()
	alice.PatchJSON(relatedUpdate+"1", change("note", "Hidden", "1")).AssertUnprocessable()
	alice.PatchJSON(relatedUpdate+"1", change("budget", "Private", "1")).AssertUnprocessable()
	alice.PatchJSON(relatedUpdate+"2", change("name", "Rollback", "3")).AssertInternalServerError().AssertDontSee("private hook")
	alice.WithHeader("If-Match", `"3"`).PatchJSON(relatedUpdate+"2", create).AssertOK().
		AssertExactJSON(map[string]string{"id": "2", "revision": "4"})
	alice.PatchJSON(relatedUpdate+"2", change("name", "Stale", "3")).AssertConflict().
		AssertDontSee("review me").AssertDontSee("Added")
	updated, err := model.Query[article]().Find(app.Context(), 2)
	if err != nil || updated.Revision != 4 || updated.Name != "Added" || updated.Owner != "alice" {
		t.Fatalf("updated article = %+v, %v", updated, err)
	}
}

func TestRelationListEnforcesChildPolicyAndDecision(t *testing.T) {
	t.Parallel()
	child := articles()
	child.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 2 {
			return resource.ErrForbidden
		}
		return nil
	}
	tab := flint.Related[library, article]("articles", "articles")
	cfg := libraryConfig(child, tab)
	cfg.Publications[0].Endpoints = []api.Endpoint{{Kind: api.RelationList, Key: "articles", Fields: []string{"name"}}}
	app := libraryApp(t, cfg).WithToken("alice")
	app.GetJSON(relatedList).AssertForbidden().AssertDontSee("Atlas")
	app.GetJSON(relatedList + "?pageSize=1").AssertOK().AssertSee("Atlas")

	child.AccessScopes = func(_ context.Context, a article) ([]access.ScopeRef, error) {
		return []access.ScopeRef{{Kind: "owner", ID: a.Owner}}, nil
	}
	child.AccessScopeQuery = func(context.Context, []access.ScopeRef) (*db.Query, error) {
		return nil, resource.ErrForbidden
	}
	cfg.Resources[1] = flint.Model(child)
	libraryApp(t, cfg).WithToken("alice").GetJSON(relatedList + "?pageSize=1").AssertForbidden()
	cfg.Publications[0].BindAccess = func(ctx context.Context) (context.Context, error) {
		return api.WithAccess(ctx, previewDecision{}), nil
	}
	libraryApp(t, cfg).WithToken("alice").GetJSON(relatedList + "?pageSize=1").AssertOK().AssertSee("Atlas")
}

func TestRelationStartupRejectsIncompatibleOperations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind       api.Operation
		key, field string
	}{
		{api.RelationList, "missing", "name"},
		{api.RelationList, "articles", "status"},
		{api.RelationCreate, "articles", "owner"},
		{api.RelationUpdate, "articles", "owner"},
		{api.RelationUpdate, "articles", "id"},
	} {
		cfg := libraryAPI()
		cfg.Publications[0].Endpoints = []api.Endpoint{{Kind: tc.kind, Key: tc.key, Fields: []string{tc.field}}}
		if _, err := api.New(cfg); err == nil || !strings.Contains(err.Error(), string(tc.kind)) {
			t.Errorf("invalid endpoint %+v returned %v", tc, err)
		}
	}
	for _, kind := range []api.Operation{api.RelationList, api.RelationCreate, api.RelationUpdate} {
		key := "name"
		if kind == api.RelationList {
			key = "owner"
		}
		cfg := libraryConfig(articles(), flint.Related[library, article]("articles", "articles"))
		cfg.Publications[0].Endpoints = []api.Endpoint{{Kind: kind, Key: "articles", Fields: []string{key}}}
		if _, err := api.New(cfg); err == nil || !strings.Contains(err.Error(), string(kind)) {
			t.Errorf("invalid %s of %s on a read-only manager returned %v", kind, key, err)
		}
	}
}

func TestRelationUpdatesCompeteForOneChildRevision(t *testing.T) {
	t.Parallel()
	app := libraryApp(t, libraryAPI())
	alice := app.WithToken("alice")
	start := make(chan struct{})
	var requests sync.WaitGroup
	var statuses [2]int
	for i, name := range []string{"First", "Second"} {
		requests.Go(func() {
			<-start
			statuses[i] = alice.PatchJSON(relatedUpdate+"2", map[string]any{
				"values": map[string]string{"name": name}, "revision": "3",
			}).Status
		})
	}
	close(start)
	requests.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{http.StatusOK, http.StatusConflict} {
		t.Fatalf("competing updates returned %v", statuses)
	}
	updated, err := model.Query[article]().Find(app.Context(), 2)
	if err != nil || updated.Revision != 4 || updated.Name != "First" && updated.Name != "Second" {
		t.Fatalf("article after competing writes = %+v, %v", updated, err)
	}
}

func TestRelationRestrictionsNarrowEachOperation(t *testing.T) {
	t.Parallel()
	cfg := libraryAPI()
	endpoints := cfg.Publications[0].Endpoints
	list, update := endpoints[0].Operation(), endpoints[2].Operation()
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{
			Operations: []api.Operation{list, update},
			Fields:     map[api.Operation][]string{list: {"name"}, update: {"note"}},
			PageSize:   1,
		}, nil
	}
	alice := libraryApp(t, cfg).WithToken("alice")
	alice.GetJSON(relatedList).AssertOK().AssertExactJSON(map[string]any{
		"items": []map[string]string{{"name": "Atlas"}}, "revisions": []string{"1"}, "page": 1, "pageSize": 1, "hasNext": true,
	})
	alice.GetJSON(relatedList + "?pageSize=2").AssertBadRequest()
	alice.GetJSON(relatedList + "?fields=id").AssertBadRequest()
	body := map[string]any{"values": map[string]string{"name": "Blocked"}}
	alice.PostJSON(relatedCreate, body).AssertForbidden()
	body["revision"] = "3"
	alice.PatchJSON(relatedUpdate+"2", body).AssertUnprocessable()
	body["values"] = map[string]string{"note": "Changed"}
	alice.PatchJSON(relatedUpdate+"2", body).AssertOK().AssertExactJSON(map[string]string{"id": "2", "revision": "4"})
}
