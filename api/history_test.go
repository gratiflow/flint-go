package api_test

import (
	"context"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/resource"
)

func articleHistory(source history.Source) api.Config {
	cfg := articleAPI()
	res := articles()
	res.History = history.For[article]().Fields("name", "note", "budget", "status").Mask("status").
		AuthorizeView(func(_ context.Context, row article) error {
			if row.ID == 4 {
				return resource.ErrForbidden
			}
			return nil
		}).AllowRestore().AuthorizeRestore(func(_ context.Context, row article) error {
		if row.ID == 2 {
			return resource.ErrForbidden
		}
		return nil
	})
	if source == nil {
		cfg.Journal = audit.New(audit.Config{
			Prefix: "api_audit_", Authorize: func(context.Context, audit.Entry) error { return nil },
		})
	} else {
		res.History.ExternalSource(source)
	}
	cfg.Resources[0] = flint.Model(res)
	cfg.Publications[1].Endpoints = []api.Endpoint{
		{Kind: api.History, Fields: []string{"name", "note", "budget"}},
		{Kind: api.Compare, Fields: []string{"name", "budget"}},
		{Kind: api.RestoreVersion, Fields: []string{"name", "note", "budget"}},
	}
	return cfg
}

func TestHistoryRequiresConfiguredSourceAndFields(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(nil)
	cfg.Journal = nil
	if _, err := api.New(cfg); err == nil {
		t.Fatal("published history without a journal or external source")
	}
	cfg = articleHistory(nil)
	for _, endpoint := range []api.Endpoint{
		{Kind: api.History},
		{Kind: api.History, Fields: []string{"owner"}},
		{Kind: api.Compare, Fields: []string{"status"}},
		{Kind: api.RestoreVersion, Fields: []string{"name", "name"}},
	} {
		cfg.Publications[1].Endpoints = []api.Endpoint{endpoint}
		if _, err := api.New(cfg); err == nil {
			t.Fatalf("accepted invalid history projection %+v", endpoint)
		}
	}
	res := articles()
	res.History = history.For[article]().Fields("name").AuthorizeView(func(context.Context, article) error { return nil })
	cfg.Resources[0] = flint.Model(res)
	cfg.Publications[1].Endpoints = []api.Endpoint{{Kind: api.RestoreVersion, Fields: []string{"name"}}}
	if _, err := api.New(cfg); err == nil {
		t.Fatal("published restore without AllowRestore")
	}
}

func TestServiceClientHistoryAttribution(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(nil)
	p := &cfg.Publications[1]
	p.Authenticate = func(*web.Request) (api.Identity, error) {
		return api.Identity{Principal: flint.Principal{Namespace: "flint-service", Subject: "orders"}}, nil
	}
	p.Authorize = func(context.Context, api.Operation) error { return nil }
	app := newApp(t, cfg)
	for _, migration := range cfg.Journal.Migrations() {
		if err := migration.Run(app.Context()); err != nil {
			t.Fatal(err)
		}
	}
	app.WithToken("orders").PostJSON("/api/workspace", map[string]any{"values": map[string]string{"name": "Service"}}).
		AssertCreated()
	page, err := cfg.Journal.List(app.Context(), audit.Filter{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("journal: %v, %v", page, err)
	}
	got := page.Entries[0].Actor
	if got.Kind != "service" || got.Namespace != "flint-service" || got.Subject != "orders" {
		t.Fatalf("service attribution: %+v", got)
	}
}

func TestJournalHistoryFromAPIWrites(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(nil)
	limit := 0
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{PageSize: limit, Fields: map[api.Operation][]string{
			api.History: {"name"}, api.RestoreVersion: {"name"},
		}}, nil
	}
	app := newApp(t, cfg)
	for _, migration := range cfg.Journal.Migrations() {
		if err := migration.Run(app.Context()); err != nil {
			t.Fatal(err)
		}
	}
	const (
		path    = "/api/workspace/5"
		list    = path + "/-/history"
		compare = path + "/-/compare"
		restore = path + "/-/restore-version"
	)
	alice := app.WithToken("alice")
	alice.PostJSON("/api/workspace", map[string]any{"values": map[string]string{"name": "First"}}).
		AssertCreated().AssertJSONPath("id", "5")
	alice.PatchJSON(path, map[string]any{
		"revision": "1", "values": map[string]string{"name": "Second", "note": "internal"},
	}).AssertOK().AssertJSONPath("revision", "2")
	app.GetJSON(list).AssertUnauthorized()
	alice.GetJSON("/api/workspace/3/-/history").AssertNotFound()
	alice.GetJSON("/api/workspace/4/-/history").AssertForbidden()
	alice.GetJSON(list).AssertOK().AssertJSONCount("entries", 2).AssertJSONPath("revision", "2").
		AssertJSONPath("entries.0.id", "2").AssertJSONPath("entries.0.changes.0.after", "Second").
		AssertJSONPath("entries.1.id", "1").AssertJSONPath("entries.1.changes.0.after", "First").
		AssertDontSee("note").AssertDontSee("internal").AssertDontSee("alice").AssertDontSee("restorable")
	alice.GetJSON(list+"?cursor=2").AssertOK().AssertJSONCount("entries", 1).AssertJSONPath("entries.0.id", "1")
	limit = 1
	alice.GetJSON(list).AssertOK().AssertJSONCount("entries", 1).AssertJSONPath("entries.0.id", "2").AssertJSONPath("next", "2")
	alice.GetJSON(list+"?cursor=2").AssertOK().AssertJSONCount("entries", 1).AssertJSONPath("entries.0.id", "1").
		AssertJSONMissingPath("next")
	alice.GetJSON(list + "?cursor=1&cursor=2").AssertBadRequest()
	alice.GetJSON(compare + "?from=1&to=2").AssertOK().AssertExactJSON(map[string]any{
		"changes": []map[string]string{{"key": "name", "before": "First", "after": "Second"}},
	})
	alice.GetJSON(compare + "?from=1&from=2&to=2").AssertBadRequest()
	alice.GetJSON(compare + "?from=1&to=").AssertBadRequest()
	alice.GetJSON(compare + "?from=1&to=2&fields=note").AssertBadRequest()
	alice.GetJSON("/api/workspace/2/-/compare?from=1&to=2").AssertNotFound()
	command := history.RestoreCommand{Version: "1", Revision: "2", Fields: []string{"name", "note"}}
	alice.PostJSON(restore, command).AssertUnprocessable()
	command.Fields = nil
	alice.PostJSON(restore, command).AssertBadRequest()
	command.Fields = []string{"name"}
	alice.PostJSON("/api/workspace/2/-/restore-version", command).AssertForbidden()
	alice.PostJSON("/api/workspace/3/-/restore-version", command).AssertNotFound()
	alice.WithHeader("If-Match", `"1"`).PostJSON(restore, command).AssertBadRequest()
	alice.PostJSON(restore, command).AssertOK().AssertExactJSON(map[string]string{"id": "5", "revision": "3"})
	alice.PostJSON(restore, command).AssertConflict().AssertDontSee("internal")
	alice.GetJSON(path).AssertOK().AssertJSONPath("data.name", "First").AssertJSONPath("data.note", "internal")
	page, err := cfg.Journal.List(app.Context(), audit.Filter{Snapshots: true})
	if err != nil || len(page.Entries) != 3 || page.Entries[0].Kind != "record.version_restored" ||
		page.Entries[0].Source != audit.API || page.Entries[0].Actor.Subject != "alice" ||
		page.Entries[1].After["note"] != "internal" {
		t.Fatalf("expected three committed writes with attribution and private snapshots: %+v, %v", page, err)
	}
}

type listOnlyArchive struct{ history.Source }

func TestHistoryListOnlySource(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(articleArchive{})
	res := articles()
	res.History = history.For[article]().Fields("name").ExternalSource(listOnlyArchive{articleArchive{}}).
		AuthorizeView(func(context.Context, article) error { return nil })
	cfg.Resources[0] = flint.Model(res)
	cfg.Publications[1].Endpoints = []api.Endpoint{{Kind: api.Compare, Fields: []string{"name"}}}
	if _, err := api.New(cfg); err == nil {
		t.Fatal("published comparison without a version finder")
	}
	cfg.Publications[1].Endpoints[0].Kind = api.History
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{Fields: map[api.Operation][]string{api.History: {}}}, nil
	}
	alice := newApp(t, cfg).WithToken("alice")
	alice.GetJSON("/api/workspace/1/-/history?cursor=opaque%2B").AssertForbidden()
}

type articleArchive struct{}

type pagedArchive struct{ articleArchive }

func (pagedArchive) List(_ context.Context, q history.Query) (history.ExternalPage, error) {
	if q.Limit != 1 {
		return history.ExternalPage{}, resource.ErrInvalidQuery
	}
	switch q.Cursor {
	case "":
		return history.ExternalPage{Entries: []history.ExternalEntry{archiveEntry("new")}, Next: "opaque+"}, nil
	case "opaque+":
		return history.ExternalPage{Entries: []history.ExternalEntry{archiveEntry("old")}}, nil
	default:
		return history.ExternalPage{Entries: []history.ExternalEntry{archiveEntry("new"), archiveEntry("old")}}, nil
	}
}

func TestHistoryLimitsWithoutList(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(pagedArchive{})
	p := &cfg.Publications[1]
	p.Endpoints = p.Endpoints[:1]
	p.PageSize, p.List = 3, nil
	grant := &api.Restrictions{Operations: []api.Operation{api.History}, Fields: map[api.Operation][]string{api.History: {"name"}}}
	if grant.Covers(api.History) {
		t.Fatal("a history grant without a limit must deny")
	}
	grant.PageSize = 1
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) { return grant, nil }
	alice := newApp(t, cfg).WithToken("alice")
	const path = "/api/workspace/1/-/history"
	alice.GetJSON(path).AssertOK().AssertJSONCount("entries", 1).
		AssertJSONPath("entries.0.id", "new").AssertJSONPath("next", "opaque+")
	alice.GetJSON(path+"?cursor=opaque%2B").AssertOK().AssertJSONPath("entries.0.id", "old").AssertJSONMissingPath("next")
	alice.GetJSON(path + "?cursor=over").AssertInternalServerError().AssertDontSee("old")
}

func (articleArchive) List(_ context.Context, q history.Query) (history.ExternalPage, error) {
	if q.RecordID != "1" || q.Resource != "articles" || q.Cursor != "opaque+" {
		return history.ExternalPage{}, resource.ErrInvalidQuery
	}
	return history.ExternalPage{Entries: []history.ExternalEntry{archiveEntry("old")}, Next: "page-2"}, nil
}

func (articleArchive) Find(_ context.Context, key, id, version string) (history.ExternalEntry, error) {
	if key != "articles" || id != "1" {
		return history.ExternalEntry{}, resource.ErrNotFound
	}
	return archiveEntry(version), nil
}

func archiveEntry(version string) history.ExternalEntry {
	return history.ExternalEntry{
		ID: version, Actor: "internal actor", Kind: "internal kind", GroupID: "internal group",
		After:            map[string]any{"name": version, "note": version + " note", "budget": version + " budget"},
		CompleteSnapshot: version != "partial",
	}
}

type changingArchive struct {
	articleArchive
	lookups  int
	mismatch int
}

func (a *changingArchive) Find(_ context.Context, _, _, version string) (history.ExternalEntry, error) {
	a.lookups++
	entry := archiveEntry(version)
	if a.mismatch == a.lookups {
		entry.ID = "different"
	}
	return entry, nil
}

func TestHistoryRequiresExactExternalVersion(t *testing.T) {
	t.Parallel()
	const path = "/api/workspace/1/-/"
	for _, mismatch := range []int{1, 2} {
		archive := &changingArchive{mismatch: mismatch}
		alice := newApp(t, articleHistory(archive)).WithToken("alice")
		alice.GetJSON(path + "compare?from=old&to=new").AssertNotFound().AssertDontSee("different")
		archive.lookups = 0
		cmd := history.RestoreCommand{Version: "old", Revision: "1", Fields: []string{"name"}}
		alice.PostJSON(path+"restore-version", cmd).AssertForbidden()
		alice.GetJSON("/api/workspace/1").AssertOK().AssertJSONPath("data.name", "Atlas").AssertJSONPath("revision", "1")
	}
}

func TestHistoryHidesEventsWhenTheLastFieldIsHidden(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(articleArchive{})
	for i := range cfg.Publications[1].Endpoints {
		cfg.Publications[1].Endpoints[i].Fields = []string{"note"}
	}
	alice := newApp(t, cfg).WithToken("alice")
	const path = "/api/workspace/1/-/"
	alice.GetJSON(path + "history?cursor=opaque%2B").AssertForbidden().AssertDontSee("page-2")
	alice.GetJSON(path + "compare?from=old&to=new").AssertForbidden()
	cmd := history.RestoreCommand{Version: "old", Revision: "1", Fields: []string{"note"}}
	alice.PostJSON(path+"restore-version", cmd).AssertForbidden()
}

func TestExternalHistoryUsesCurrentRecordAndFieldPolicies(t *testing.T) {
	t.Parallel()
	cfg := articleHistory(articleArchive{})
	cfg.Publications[1].Endpoints[1].Fields = []string{"name", "note", "budget"}
	alice := newApp(t, cfg).WithToken("alice")
	const path = "/api/workspace/1/-/"
	alice.GetJSON(path + "history?cursor=opaque%2B").AssertOK().AssertExactJSON(map[string]any{
		"revision": "1", "next": "page-2", "entries": []map[string]any{{
			"id": "old", "version": true,
			"changes": []map[string]string{{"key": "name", "before": "—", "after": "old"}},
		}},
	})
	alice.GetJSON(path + "compare?from=old&to=new").AssertOK().AssertExactJSON(map[string]any{
		"changes": []map[string]string{{"key": "name", "before": "old", "after": "new"}},
	})
	cmd := history.RestoreCommand{Version: "partial", Revision: "1", Fields: []string{"name"}}
	alice.PostJSON(path+"restore-version", cmd).AssertForbidden()
	cmd.Version, cmd.Fields = "old", []string{"note"}
	alice.PostJSON(path+"restore-version", cmd).AssertBadRequest()
	cmd.Fields, cmd.Revision = []string{"name"}, ""
	alice.PostJSON(path+"restore-version", cmd).AssertBadRequest()
	alice.WithHeader("If-Match", `"1"`).PostJSON(path+"restore-version", cmd).AssertOK().AssertJSONPath("revision", "2")
	alice.GetJSON("/api/workspace/1").AssertOK().AssertJSONPath("data.name", "old")
}
