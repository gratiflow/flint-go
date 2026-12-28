package api_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const (
	filePath     = "/api/workspace/"
	downloadNote = "/-/file-download?field=note"
	uploadNote   = "/-/file-upload?field=note"
	deleteNote   = "/-/file-delete?field=note"
	oldObject    = "private/old-object.txt"
)

func fileArticles() flint.Resource[article] {
	res := articles()
	res.Fields = []flint.Field{
		fields.Text("name", "Name"),
		fields.FileFromProfile("note", "Note", "documents"),
		fields.FileFromProfile("budget", "Budget", "documents"),
	}
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 4 {
			return resource.ErrForbidden
		}
		return nil
	}
	return res
}

func fileAPI(res flint.Resource[article]) api.Config {
	keys := []string{"note", "budget"}
	return api.Config{
		Resources: []flint.Registration{flint.Model(res)},
		UploadProfiles: map[string]resource.Upload{
			"documents": {Directory: "private", Disk: "docs", MaxBytes: 64, MediaTypes: []string{"text/plain"}},
		},
		Publications: []api.Publication{{
			Name: "workspace", Resource: "articles", Path: "/workspace",
			Authenticate: authenticate, Authorize: authorize,
			Endpoints: []api.Endpoint{
				{Kind: api.FileDownload, Fields: keys},
				{Kind: api.FileUpload, Fields: keys},
				{Kind: api.FileDelete, Fields: keys},
			},
		}},
	}
}

func fileApp(t *testing.T, cfg api.Config) *laraveltest.Client {
	t.Helper()
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	app := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server},
		Configure: func(c *config.Config, _ *config.Env) {
			c.Filesystems.Disks["docs"] = config.LocalDisk{Root: root}
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "memory"}))
	for _, sql := range []string{
		`CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)`,
		`INSERT INTO articles VALUES
			(1, 'Hidden', 'alice', 'active', 'private/old-object.txt', '', 1),
			(2, 'Allowed', 'alice', 'draft', 'private/old-object.txt', 'private/old-object.txt', 1),
			(3, 'Scoped', 'bob', 'draft', 'private/old-object.txt', '', 1),
			(4, 'Denied', 'alice', 'draft', 'private/old-object.txt', '', 1),
			(5, 'Rollback', 'alice', 'draft', 'private/old-object.txt', '', 1),
			(6, 'Invalid', 'alice', 'draft', 'outside/hidden.txt', '', 1)`,
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{oldObject, "outside/hidden.txt"} {
		if err := app.Disk("docs").Put(app.Context(), name, []byte("old contents")); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func noteFile(text string) webtest.File {
	return webtest.File{Field: "file", Name: "untrusted.pdf", Content: []byte(text)}
}

func TestFileReplaceAndDetach(t *testing.T) {
	t.Parallel()
	cfg := fileAPI(fileArticles())
	cfg.Publications[0].Respond = func(_ context.Context, op api.Operation, status int, body any) *web.Response {
		if op == api.FileDownload {
			return web.Abort(http.StatusTeapot)
		}
		return web.JSON(body).WithStatus(status)
	}
	app := fileApp(t, cfg)
	alice := app.WithToken("alice")
	const record = filePath + "2"
	const replacement = "new plain text"
	old := alice.Get(record + downloadNote).AssertOK().AssertSee("old contents")
	disposition := old.Header.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, "attachment") || strings.Contains(disposition, "old-object") ||
		old.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected download headers %v", old.Header)
	}
	initial := alice.WithHeader("If-Match", `"1"`)
	initial.Upload(record+uploadNote, nil, noteFile(replacement)).AssertOK().
		AssertExactJSON(map[string]string{"id": "2", "revision": "2"})
	row, err := model.Find[article](app.Context(), 2)
	if err != nil || row.Note == oldObject || !strings.HasPrefix(row.Note, "private/") || strings.Contains(row.Note, "untrusted") {
		t.Fatalf("unexpected stored key on row %+v, error %v", row, err)
	}
	app.Disk("docs").AssertContents(row.Note, replacement).AssertContents(oldObject, "old contents")
	initial.Upload(record+uploadNote, nil, noteFile("stale")).AssertConflict().AssertDontSee("private")
	initial.Delete(record + deleteNote).AssertConflict()
	alice.Get(record + downloadNote).AssertOK().AssertSee(replacement)
	current := alice.WithHeader("If-Match", `"2"`)
	current.Delete(record + deleteNote).AssertOK().AssertExactJSON(map[string]string{"id": "2", "revision": "3"})
	alice.Get(record + downloadNote).AssertNotFound().AssertDontSee(replacement)
	app.Disk("docs").AssertContents(row.Note, replacement)
	alice.WithHeader("If-Match", `"3"`).Upload(record+uploadNote, nil, noteFile("reattached")).AssertOK()
	alice.Get(record + downloadNote).AssertOK().AssertSee("reattached")
}

func TestFilePolicyRevocationAndRollback(t *testing.T) {
	t.Parallel()
	cfg := fileAPI(fileArticles())
	var revoked atomic.Bool
	cfg.Settings = func(ctx context.Context, _ string) (*api.Restrictions, error) {
		if !api.RequiresFreshDecision(ctx) {
			t.Error("file operations must bypass cached grants")
		}
		rules := &api.Restrictions{}
		if revoked.Load() {
			rules.Fields = map[api.Operation][]string{
				api.FileDownload: {"budget"}, api.FileUpload: {"budget"}, api.FileDelete: {"budget"},
			}
		}
		return rules, nil
	}
	app := fileApp(t, cfg)
	alice := app.WithToken("alice")
	write := alice.WithHeader("If-Match", `"1"`)
	app.Get(filePath + "2" + downloadNote).AssertUnauthorized()
	app.WithToken("bob").Get(filePath + "2" + downloadNote).AssertForbidden()
	alice.Get(filePath + "6" + downloadNote).AssertNotFound().AssertDontSee("old contents")
	denied := func(id, field string, status int) {
		t.Helper()
		base := filePath + id + "/-/file-"
		alice.Get(base + "download?field=" + field).AssertStatus(status).AssertDontSee("old contents")
		write.Upload(base+"upload?field="+field, nil, noteFile("denied")).AssertStatus(status)
		write.Delete(base + "delete?field=" + field).AssertStatus(status)
	}
	denied("3", "note", http.StatusNotFound)
	denied("4", "note", http.StatusForbidden)
	denied("1", "note", http.StatusForbidden)
	denied("2", "budget", http.StatusForbidden)
	alice.Get(filePath + "2" + downloadNote).AssertOK()
	revoked.Store(true)
	denied("2", "note", http.StatusForbidden)
	revoked.Store(false)
	for key, err := range app.Disk("docs").Files(app.Context(), "private") {
		if err != nil || key != oldObject {
			t.Fatalf("unauthorized upload reached storage: key %q, error %v", key, err)
		}
	}
	const failed = filePath + "5"
	write.Upload(failed+uploadNote, nil, noteFile("rollback")).AssertInternalServerError().AssertDontSee("hook")
	write.Delete(failed + deleteNote).AssertInternalServerError().AssertDontSee("private")
	alice.Get(failed + downloadNote).AssertOK().AssertSee("old contents")
	row, err := model.Find[article](app.Context(), 5)
	if err != nil || row.Revision != 1 || row.Note != oldObject {
		t.Fatalf("failed writes changed row %+v, error %v", row, err)
	}
}

func TestFileRechecksEditPolicyUnderLock(t *testing.T) {
	t.Parallel()
	res := fileArticles()
	var checked atomic.Bool
	res.AuthorizeEdit = func(_ context.Context, _ article) error {
		if checked.Swap(true) {
			return resource.ErrForbidden
		}
		return nil
	}
	app := fileApp(t, fileAPI(res))
	const record = filePath + "2"
	alice := app.WithToken("alice")
	alice.WithHeader("If-Match", `"1"`).Upload(record+uploadNote, nil, noteFile("new contents")).AssertForbidden()
	alice.Get(record + downloadNote).AssertOK().AssertSee("old contents")
	row, err := model.Find[article](app.Context(), 2)
	if err != nil || row.Revision != 1 || row.Note != oldObject {
		t.Fatalf("edit revocation failed for row %+v, error %v", row, err)
	}
}

func TestFileInvalidInput(t *testing.T) {
	t.Parallel()
	app := fileApp(t, fileAPI(fileArticles()))
	alice := app.WithToken("alice")
	const record = filePath + "2"
	const target = record + uploadNote
	for _, raw := range []string{"", "?field=", "?field=note&field=budget", "?field=note&path=private", "?field=../note"} {
		alice.Get(record + "/-/file-download" + raw).AssertBadRequest()
	}
	alice.Get(record + "/-/file-download?field=name").AssertForbidden()
	alice.Upload(target, nil, noteFile("no revision")).AssertBadRequest()
	alice.Delete(record + deleteNote).AssertBadRequest()
	alice.WithHeader("If-Match", "*").Delete(record + deleteNote).AssertBadRequest()
	write := alice.WithHeader("If-Match", `"1"`)
	write.DeleteJSON(record+deleteNote, map[string]string{"path": oldObject}).AssertBadRequest()
	write.PostJSON(target, map[string]string{"file": oldObject}).AssertBadRequest()
	write.Upload(target, url.Values{"path": {oldObject}}, noteFile("bad")).AssertBadRequest()
	write.Upload(target, url.Values{"file": {oldObject}}, noteFile("bad")).AssertBadRequest()
	write.Upload(target, nil, noteFile("first"), noteFile("second")).AssertStatus(http.StatusRequestEntityTooLarge)
	write.Upload(target, nil, noteFile("%PDF-1.4\n")).AssertUnprocessable()
	write.Upload(target, nil, noteFile(strings.Repeat("a", 65))).AssertUnprocessable()
	write.Upload(target, nil, noteFile(strings.Repeat("a", 80<<10))).AssertStatus(http.StatusRequestEntityTooLarge)
	alice.Get(record + downloadNote).AssertOK().AssertSee("old contents")
}

func TestFileInvalidPublication(t *testing.T) {
	t.Parallel()
	for _, ep := range []api.Endpoint{
		{Kind: api.FileDownload},
		{Kind: api.FileUpload, Fields: []string{"name"}},
		{Kind: api.FileDelete, Fields: []string{"unknown"}},
		{Kind: api.FileUpload, Key: "note", Fields: []string{"note"}},
	} {
		cfg := fileAPI(fileArticles())
		cfg.Publications[0].Endpoints = []api.Endpoint{ep}
		if _, err := api.New(cfg); err == nil {
			t.Fatalf("accepted invalid declaration %+v", ep)
		}
	}
	for _, change := range []func(*flint.Resource[article]){
		func(res *flint.Resource[article]) { res.Concurrency = flint.Concurrency{} },
		func(res *flint.Resource[article]) { res.Fields[1].Required = true },
		func(res *flint.Resource[article]) { res.Fields[1].Read = false },
	} {
		res := fileArticles()
		change(&res)
		if _, err := api.New(fileAPI(res)); err == nil {
			t.Fatal("accepted incompatible file declaration")
		}
	}
}

func TestFileDiskRegistration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cases := []struct {
		name       string
		disk       config.Disk
		detachOnly bool
		wantError  bool
	}{
		{name: "missing", wantError: true},
		{name: "public", disk: config.LocalDisk{Root: root, Public: true}, wantError: true},
		{name: "public fallback", disk: config.ReadThroughDisk{Primary: "local", Fallback: "public"}, wantError: true},
		{name: "private migration", disk: config.ReadThroughDisk{Primary: "local", Fallback: "archive"}},
		{name: "detach without storage", detachOnly: true},
	}
	for _, tc := range cases {
		cfg := fileAPI(fileArticles())
		if tc.detachOnly {
			cfg.Publications[0].Endpoints = cfg.Publications[0].Endpoints[2:]
		}
		server, err := api.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		app, err := laravel.New(laravel.Options{
			Env:     config.NewEnv(map[string]string{"APP_ENV": "testing", "APP_BASE_PATH": root, "DATABASE_URL": "sqlite::memory:"}),
			Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server},
			Configure: func(c *config.Config, _ *config.Env) {
				c.Filesystems.Disks["archive"] = config.LocalDisk{Root: root}
				if tc.disk != nil {
					c.Filesystems.Disks["docs"] = tc.disk
				}
			},
		})
		if err == nil {
			_ = app.Close()
		}
		if tc.wantError && (err == nil || !strings.Contains(err.Error(), "requires private file storage")) ||
			!tc.wantError && err != nil {
			t.Fatalf("%s: registration error %v", tc.name, err)
		}
	}
}
