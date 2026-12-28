package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type note struct {
	ID        int64
	Owner     string
	Name      string
	Revision  int64
	DeletedAt *time.Time
}

func (note) TableName() string { return "notes" }

type trashOptions struct {
	paging     datagrid.Pagination
	listener   db.Listener
	hideName   bool
	permanent  bool
	allowList  func(context.Context, *note) bool
	afterWrite func(context.Context, resource.Operation, note) error
}

func trashApp(t *testing.T, opts trashOptions) *laraveltest.Client {
	t.Helper()
	notes := flint.Model(flint.Resource[note]{
		Key: "notes", Title: "Notes", Concurrency: flint.Revision("revision"),
		SoftDelete: true, BulkRestore: true, BulkTrash: true, ForceDelete: true, BulkForceDelete: true,
		Fields: []flint.Field{
			fields.Integer("id", "ID"), fields.Text("owner", "Owner"), fields.Text("name", "Name", fields.Editable()),
		},
		Scope: func(ctx context.Context, q *model.Builder[note]) *model.Builder[note] {
			return q.WhereEq("owner", owner(ctx))
		},
		Authorize: func(ctx context.Context, op resource.Operation, row *note) error {
			if op == resource.ForceDelete && !opts.permanent {
				return resource.ErrForbidden
			}
			if op == resource.List && opts.allowList != nil && !opts.allowList(ctx, row) {
				return resource.ErrForbidden
			}
			return nil
		},
		Pagination: opts.paging,
		AfterWrite: opts.afterWrite,
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			if opts.hideName {
				return resource.AllFields().Hide("name"), nil
			}
			return resource.AllFields(), nil
		},
		AuthorizeRecordFields: func(_ context.Context, n note) (resource.FieldPolicy, error) {
			if n.ID == 2 {
				return resource.AllFields().Hide("name"), nil
			}
			return resource.AllFields(), nil
		},
	})
	endpoints := []api.Endpoint{
		{Kind: api.Trash, Fields: []string{"id", "name"}},
		{Kind: api.Restore},
		{Kind: api.ForceDelete},
		{Kind: api.BulkDelete},
		{Kind: api.BulkRestore},
		{Kind: api.BulkForceDelete},
	}
	server, err := api.New(api.Config{
		Resources: []flint.Registration{notes}, Publications: []api.Publication{{
			Name: "workspace", Resource: "notes", Path: "/notes", List: []string{"id", "name"},
			Detail: []string{"id", "name"}, Delete: true,
			Authenticate: authenticate, Authorize: authorize, Endpoints: endpoints,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server}, QueryListener: opts.listener,
	},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx := app.Context()
	if err = schema.Create(ctx, "notes", func(t *schema.Blueprint) {
		t.ID()
		t.String("owner")
		t.String("name")
		t.BigInteger("revision")
		t.SoftDeletes()
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, row := range []*note{
		{ID: 1, Name: "Visible", Owner: "alice", Revision: 1},
		{ID: 2, Name: "Hidden", Owner: "alice", Revision: 1},
		{ID: 3, Name: "Other", Owner: "bob", Revision: 1, DeletedAt: &now},
	} {
		if err = model.Create(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	return app.WithToken("alice")
}

const notesPath = "/api/notes/"

func TestListAndTrashSkipCounts(t *testing.T) {
	t.Parallel()
	var reads queryReads
	app := trashApp(t, trashOptions{listener: reads.listen, paging: datagrid.Pagination{Style: datagrid.Links}})
	for _, path := range []string{"/api/notes", notesPath + "-/trash"} {
		if path != "/api/notes" {
			app.PostJSON(notesPath+"-/bulk-delete", batch("1", "2")).AssertNoContent()
		}
		reads = nil
		app.GetJSON(path+"?pageSize=1").AssertOK().AssertJSONPath("hasNext", true).
			AssertJSONCount("items", 1).AssertJSONPath("items.0.id", "1")
		reads.check(t, path, 1)
		app.GetJSON(path+"?pageSize=1&page=2").AssertOK().AssertJSONPath("hasNext", false).
			AssertJSONCount("items", 1).AssertJSONPath("items.0.id", "2").AssertDontSee("Hidden")
		reads.check(t, path, 1)
		app.GetJSON(path+"?pageSize=1&page=3").AssertOK().AssertJSONPath("hasNext", false).AssertJSONCount("items", 0)
		reads.check(t, path, 1)
		app.GetJSON(path+"?pageSize=3").AssertOK().AssertJSONPath("hasNext", false).AssertJSONCount("items", 2)
		reads.check(t, path, 1)
	}
}

func TestBulkTrashReadsSelectionOnce(t *testing.T) {
	t.Parallel()
	var reads queryReads
	app := trashApp(t, trashOptions{listener: reads.listen, permanent: true})
	// One selection read and one fresh read of the second row after the first write.
	reads = nil
	for _, step := range []struct{ path, revision string }{
		{"bulk-delete", "1"}, {"bulk-restore", "2"}, {"bulk-delete", "3"}, {"bulk-force-delete", "4"},
	} {
		app.PostJSON(notesPath+"-/"+step.path, map[string]any{
			"confirmed": true, "records": []resource.RevisionedID{{ID: "2", Revision: step.revision}, {ID: "1", Revision: step.revision}},
		}).AssertNoContent()
		dialect := db.From(app.Context()).Dialect()
		membership := " in ("
		if dialect == db.Postgres {
			membership = " = any("
		}
		if len(reads) == 0 || !strings.Contains(strings.ToLower(reads[0]), membership) {
			t.Fatalf("%s: expected one lookup for both IDs, got %v", step.path, reads)
		}
		want := 2
		if dialect == db.MySQL && step.path != "bulk-force-delete" {
			// Without UPDATE RETURNING, Laravel rereads the written columns.
			want += 2
			for _, i := range []int{1, 3} {
				if len(reads) <= i || !strings.HasPrefix(reads[i], "select `deleted_at`, `revision` from") {
					t.Fatalf("%s: expected two readbacks of updated values, got %v", step.path, reads)
				}
			}
		}
		reads.check(t, step.path, want)
	}
	app.GetJSON(notesPath+"-/trash").AssertOK().AssertJSONCount("items", 0)
}

func TestBulkTrashAuthorizesBeforeReadingInTransaction(t *testing.T) {
	t.Parallel()
	var reads queryReads
	app := trashApp(t, trashOptions{
		listener: reads.listen, permanent: true,
		allowList: func(ctx context.Context, row *note) bool {
			return row != nil || !db.InTransaction(ctx)
		},
	})
	reads = nil
	for _, op := range []string{"bulk-delete", "bulk-restore", "bulk-force-delete"} {
		app.PostJSON(notesPath+"-/"+op, batch("1", "3")).AssertForbidden()
		reads.check(t, op, 0)
	}
	app.GetJSON(notesPath+"1").AssertOK().AssertJSONPath("revision", "1")
}

func TestTrashRestoreDoesNotGrantPermanentDeletion(t *testing.T) {
	app := trashApp(t, trashOptions{})
	app.WithHeader("If-Match", `"1"`).DeleteJSON(notesPath + "1").AssertNoContent()
	app.GetJSON(notesPath + "1").AssertNotFound()
	app.GetJSON(notesPath+"-/trash").AssertOK().AssertJSONPath("revisions.0", "2").AssertJSONCount("items", 1).
		AssertSee("Visible").AssertDontSee("Other").AssertDontSee("owner")
	app.WithHeader("If-Match", `"2"`).DeleteJSON(notesPath + "1/-/force-delete").AssertForbidden()
	app.PostJSON(notesPath+"1/-/restore", map[string]string{"revision": "1"}).AssertConflict()
	app.PostJSON(notesPath+"1/-/restore", map[string]string{"revision": "2"}).AssertNoContent()
	app.GetJSON(notesPath+"1").AssertOK().AssertJSONPath("revision", "3")
	app.GetJSON(notesPath+"-/trash").AssertOK().AssertJSONCount("items", 0)
}

func TestTrashValidatesHiddenFieldsOnEmptyPages(t *testing.T) {
	app := trashApp(t, trashOptions{hideName: true})
	app.GetJSON(notesPath+"-/trash?fields=id&page=3").AssertOK().AssertJSONCount("items", 0)
	app.GetJSON(notesPath + "-/trash?fields=name&page=3").AssertBadRequest()
	app.GetJSON(notesPath + "-/trash?fields=unknown&page=3").AssertBadRequest()
}

func TestBulkTrashLifecycle(t *testing.T) {
	for _, style := range []string{datagrid.PreviousNext, datagrid.LoadMore} {
		t.Run(style, func(t *testing.T) {
			checkTrashLifecycle(t, trashOptions{permanent: true, paging: datagrid.Pagination{Style: style}})
		})
	}
}

func checkTrashLifecycle(t *testing.T, opts trashOptions) {
	t.Helper()
	app := trashApp(t, opts)
	app.PostJSON(notesPath+"-/bulk-delete", batch("1", "2")).AssertNoContent()
	app.GetJSON(notesPath+"-/trash").AssertOK().AssertJSONCount("items", 2).AssertDontSee("Hidden").AssertDontSee("Other")
	app.GetJSON(notesPath + "-/trash?fields=owner").AssertBadRequest()
	app.PostJSON(notesPath+"-/bulk-restore", batch("1", "2")).AssertConflict()
	restore := map[string]any{
		"confirmed": true, "records": []resource.RevisionedID{{ID: "1", Revision: "2"}, {ID: "2", Revision: "2"}},
	}
	app.PostJSON(notesPath+"-/bulk-restore", restore).AssertNoContent()
	app.GetJSON(notesPath+"1").AssertOK().AssertJSONPath("revision", "3")
	for _, id := range []string{"1", "2"} {
		app.WithHeader("If-Match", `"3"`).DeleteJSON(notesPath + id).AssertNoContent()
	}
	app.WithHeader("If-Match", `"4"`).DeleteJSON(notesPath + "2/-/force-delete").AssertNoContent()
	force := map[string]any{"confirmed": true, "records": []resource.RevisionedID{{ID: "1", Revision: "4"}}}
	app.PostJSON(notesPath+"-/bulk-force-delete", force).AssertNoContent()
	app.GetJSON(notesPath+"-/trash").AssertOK().AssertJSONCount("items", 0)
	count, err := db.Table("notes").Count(app.Context())
	if err != nil || count != 1 {
		t.Fatalf("rows after purge %d, %v", count, err)
	}
}

func TestTrashRequiresListPolicy(t *testing.T) {
	for _, policy := range []string{"collection", "record"} {
		t.Run(policy, func(t *testing.T) {
			block := true
			app := trashApp(t, trashOptions{permanent: true, allowList: func(_ context.Context, row *note) bool {
				if !block {
					return true
				}
				if policy == "collection" {
					return row != nil
				}
				return row == nil || row.ID != 2
			}})
			app.WithHeader("If-Match", `"1"`).DeleteJSON(notesPath + "2").AssertForbidden()
			app.PostJSON(notesPath+"-/bulk-delete", batch("1", "2")).AssertForbidden()
			block = false
			app.PostJSON(notesPath+"-/bulk-delete", batch("1", "2")).AssertNoContent()
			block = true
			selection := map[string]any{
				"confirmed": true, "records": []resource.RevisionedID{{ID: "1", Revision: "2"}, {ID: "2", Revision: "2"}},
			}
			app.PostJSON(notesPath+"2/-/restore", map[string]string{"revision": "2"}).AssertForbidden()
			app.WithHeader("If-Match", `"2"`).DeleteJSON(notesPath + "2/-/force-delete").AssertForbidden()
			app.PostJSON(notesPath+"-/bulk-restore", selection).AssertForbidden()
			app.PostJSON(notesPath+"-/bulk-force-delete", selection).AssertForbidden()
			block = false
			app.PostJSON(notesPath+"-/bulk-restore", selection).AssertNoContent()
		})
	}
}

func TestBulkTrashRechecksListAfterWrite(t *testing.T) {
	app := trashApp(t, trashOptions{
		allowList: func(_ context.Context, row *note) bool { return row == nil || row.Name != "Restricted" },
		afterWrite: func(ctx context.Context, op resource.Operation, row note) error {
			if op == resource.Delete && row.ID == 1 {
				_, err := db.Exec(ctx, "UPDATE notes SET name = 'Restricted' WHERE id = 2")
				return err
			}
			return nil
		},
	})
	app.PostJSON(notesPath+"-/bulk-delete", batch("1", "2")).AssertForbidden()
	for _, id := range []string{"1", "2"} {
		app.GetJSON(notesPath+id).AssertOK().AssertJSONPath("revision", "1")
	}
}

func TestTrashRejectsNonCanonicalID(t *testing.T) {
	app := trashApp(t, trashOptions{permanent: true})
	app.WithHeader("If-Match", `"1"`).DeleteJSON(notesPath + "01").AssertBadRequest()
	app.PostJSON(notesPath+"-/bulk-delete", batch("01")).AssertBadRequest()
	app.WithHeader("If-Match", `"1"`).DeleteJSON(notesPath + "1").AssertNoContent()
	app.PostJSON(notesPath+"01/-/restore", map[string]string{"revision": "2"}).AssertBadRequest()
	app.WithHeader("If-Match", `"2"`).DeleteJSON(notesPath + "01/-/force-delete").AssertBadRequest()
	app.PostJSON(notesPath+"1/-/restore", map[string]string{"revision": "2"}).AssertNoContent()
}

func TestTrashAndOrdinaryWritesRequireExactVisibleRows(t *testing.T) {
	cfg := articleAPI()
	res := articles()
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 4 {
			return resource.ErrForbidden
		}
		return nil
	}
	cfg.Resources[0] = flint.Model(res)
	app := newApp(t, cfg).WithToken("alice")
	patch := map[string]any{"values": map[string]string{"name": "Changed"}, "revision": "1"}
	app.PatchJSON(commandPath+"4", patch).AssertForbidden()
	app.WithHeader("If-Match", `"1"`).DeleteJSON(commandPath + "4").AssertForbidden()
	app.PatchJSON(commandPath+"02", patch).AssertBadRequest()
	app.WithHeader("If-Match", `"1"`).DeleteJSON(commandPath + "02").AssertBadRequest()
	app.GetJSON(commandPath+"2").AssertOK().AssertJSONPath("revision", "1")
}
