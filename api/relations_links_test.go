package api_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const (
	savedList   = libraryURL + "relation-list.saved"
	savedAttach = libraryURL + "relation-attach.saved/"
	savedDetach = libraryURL + "relation-detach.saved/"
)

func savedAPI() api.Config {
	child := articles()
	child.Scope = func(_ context.Context, q *model.Builder[article]) *model.Builder[article] {
		return q.WhereNe("id", 4)
	}
	child.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 3 {
			return resource.ErrForbidden
		}
		return nil
	}
	tab := flint.Related[library, article]("saved", "articles").
		AllowAttach(func(ctx context.Context, parent library, row article) error {
			if owner(ctx) != parent.ID || row.ID == 5 {
				return resource.ErrForbidden
			}
			return nil
		}).
		AllowDetach(func(_ context.Context, _ library, row article) error {
			if row.ID == 1 {
				return resource.ErrForbidden
			}
			return nil
		})
	cfg := libraryConfig(child, tab)
	cfg.Publications[0].Endpoints = []api.Endpoint{
		{Kind: api.RelationList, Key: "saved", Fields: []string{"name"}},
		{Kind: api.RelationAttach, Key: "saved"},
		{Kind: api.RelationDetach, Key: "saved"},
	}
	return cfg
}

func savedApp(t *testing.T, cfg api.Config) *laraveltest.Client {
	t.Helper()
	app := libraryApp(t, cfg)
	for _, sql := range []string{
		"CREATE TABLE reading_list (library_id TEXT, article_id INTEGER, UNIQUE(library_id,article_id))",
		"INSERT INTO reading_list VALUES ('alice',1),('bob',2)",
		"INSERT INTO articles VALUES (5,'Locked','alice','draft','secret','private',1)",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return app.WithToken("alice")
}

func TestRelationLinksRequireBothCurrentRowsAndPairPolicies(t *testing.T) {
	t.Parallel()
	alice := savedApp(t, savedAPI())
	versions := func(parent, child string) map[string]string {
		return map[string]string{"revision": parent, "childRevision": child}
	}
	current := versions("9", "3")
	alice.PostJSON(savedAttach+"2", versions("8", "3")).AssertConflict().AssertDontSee("Sketch")
	alice.PostJSON(savedAttach+"2", versions("9", "2")).AssertConflict().AssertDontSee("review me")
	alice.PostJSON(savedAttach+"2", map[string]string{"revision": "9"}).AssertBadRequest()
	alice.PostJSON(savedAttach+"2", map[string]string{"revision": "9", "childRevision": "3", "pivot": "ignored"}).AssertBadRequest()
	alice.PostJSON(savedAttach+"3", versions("9", "1")).AssertForbidden()
	alice.PostJSON(savedAttach+"4", versions("9", "1")).AssertNotFound()
	alice.PostJSON(savedAttach+"5", versions("9", "1")).AssertForbidden()
	alice.PostJSON(savedDetach+"1", versions("9", "1")).AssertForbidden()
	alice.PostJSON("/api/libraries/bob/-/relation-detach.saved/2", current).AssertForbidden()
	alice.PostJSON("/api/libraries/hidden/-/relation-attach.saved/2", current).AssertNotFound()
	alice.GetJSON(savedList).AssertOK().AssertJSONCount("items", 1).AssertSee("Atlas")
	alice.PostJSON(savedAttach+"2", current).AssertNoContent()
	alice.PostJSON(savedAttach+"2", current).AssertNotFound()
	alice.PostJSON(savedDetach+"2", versions("8", "3")).AssertConflict()
	alice.PostJSON(savedDetach+"2", versions("9", "1")).AssertConflict()
	alice.GetJSON(savedList).AssertOK().AssertJSONCount("items", 2).AssertSee("Sketch")
	alice.PostJSON(savedDetach+"2", current).AssertNoContent()
	alice.PostJSON(savedDetach+"2", current).AssertNotFound()
	alice.GetJSON(savedList).AssertOK().AssertJSONCount("items", 1).AssertSee("Atlas")
	alice.GetJSON("/api/libraries/bob/-/relation-list.saved").AssertOK().AssertJSONCount("items", 1).AssertSee("Sketch")
}

func TestRelationLinkOperationsRequireIndependentGrants(t *testing.T) {
	t.Parallel()
	cfg := savedAPI()
	attach := cfg.Publications[0].Endpoints[1].Operation()
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{Operations: []api.Operation{attach}}, nil
	}
	alice := savedApp(t, cfg)
	revisions := map[string]string{"revision": "9", "childRevision": "3"}
	alice.PostJSON(savedAttach+"2", revisions).AssertNoContent()
	alice.PostJSON(savedDetach+"2", revisions).AssertForbidden()
	cfg.Settings = nil
	cfg.Publications[0].BindAccess = func(ctx context.Context) (context.Context, error) {
		return api.WithAccess(ctx, previewDecision{}), nil
	}
	savedApp(t, cfg).PostJSON(savedAttach+"2", revisions).AssertForbidden()
}

func TestRelationLinkStartupRequiresSupportedPoliciesAndVersions(t *testing.T) {
	t.Parallel()
	allow := func(context.Context, library, article) error { return nil }
	tab := flint.Related[library, article]("saved", "articles")
	required := tab.AllowAttach(allow).AllowDetach(allow).
		PivotFields(fields.Text("label", "Label", fields.Editable(), fields.Required()))
	unversioned := articles()
	unversioned.Concurrency = flint.Concurrency{}
	unversioned.ReadOnly = true
	for _, tc := range []struct {
		op      api.Operation
		manager flint.Collection[library, article]
		child   flint.Resource[article]
		reason  string
	}{
		{api.RelationAttach, tab.AllowDetach(allow), articles(), "does not allow"},
		{api.RelationDetach, tab.AllowAttach(allow), articles(), "does not allow"},
		{api.RelationAttach, required, articles(), "required pivot"},
		{api.RelationAttach, tab.AllowAttach(allow), unversioned, "revision columns"},
	} {
		cfg := libraryConfig(tc.child, tc.manager)
		cfg.Publications[0].Endpoints = []api.Endpoint{{Kind: tc.op, Key: "saved"}}
		if _, err := api.New(cfg); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("expected %s for %s, got %v", tc.reason, tc.op, err)
		}
	}
	cfg := libraryConfig(articles(), required)
	cfg.Publications[0].Endpoints = []api.Endpoint{{Kind: api.RelationDetach, Key: "saved"}}
	if _, err := api.New(cfg); err != nil {
		t.Fatalf("detach requires no pivot input: %v", err)
	}
}
