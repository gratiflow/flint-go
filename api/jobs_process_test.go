//go:build !flintfast

package api_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/api"
)

func (h *taskHost) boot(t *testing.T, url, key string) *laraveltest.Client {
	t.Helper()
	return h.bootWithQueue(t, url, key, nil)
}

func (h *taskHost) bootWithQueue(t *testing.T, url, key string, connections map[string]queue.Connection) *laraveltest.Client {
	t.Helper()
	cfg := h.config()
	cfg.Jobs.Dispatch = nil
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": key, "DATABASE_URL": url, "QUEUE_CONNECTION": "database",
		}),
		Drivers:          []db.Driver{sqlite.Driver},
		QueueConnections: connections,
		Migrations:       []db.Migration{h.store.Migration(), {Name: "0001_01_01_000002_create_jobs_table", Run: queue.CreateTables}},
		Packages:         []laravel.Package{server},
	})
}

func TestJobRejectsSyncQueueOverride(t *testing.T) {
	h := newTasks(t)
	app := h.bootWithQueue(t, "sqlite::memory:", crypt.GenerateKey(crypt.AES256CBC),
		map[string]queue.Connection{"database": {Driver: queue.SyncDriver}})
	app.Command("migrate --force").AssertSuccessful()
	for _, sql := range []string{
		"CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)",
		"INSERT INTO articles VALUES (2,'Sketch','alice','draft','private note','private budget',1)",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	app.WithToken("key").PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusInternalServerError)
	if pending, err := h.store.Pending(app.Context(), 1); err != nil || len(pending) != 0 || h.calls.Load() != 0 {
		t.Fatalf("pending=%v, calls=%d, err=%v", pending, h.calls.Load(), err)
	}
}

func TestJobWorkerProcess(t *testing.T) {
	const fixture, appKey, mode = "FLINT_JOB_SQLITE", "FLINT_JOB_APP_KEY", "FLINT_JOB_ACTION"
	h := newTasks(t)
	if url := os.Getenv(fixture); url != "" {
		h.revoked.Store(os.Getenv(mode) == "revoke")
		worker := h.boot(t, url, os.Getenv(appKey))
		worker.Command("queue:work --stop-when-empty --max-jobs=1").AssertSuccessful()
		return
	}
	dir := t.TempDir()
	url := "sqlite://" + filepath.Join(dir, "queue.sqlite")
	key := crypt.GenerateKey(crypt.AES256CBC)
	app := h.boot(t, url, key)
	app.Command("migrate --force").AssertSuccessful()
	for _, sql := range []string{
		"CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)",
		"INSERT INTO articles VALUES (2,'Sketch','alice','draft','private note','private budget',1)",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client := app.WithToken("key")
	for _, action := range []string{"finish", "revoke"} {
		id := client.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
		type queued struct {
			Payload string `db:"payload"`
		}
		stored, err := db.Table("jobs").First[queued](app.Context())
		if err != nil || !strings.Contains(stored.Payload, id) || strings.Contains(stored.Payload, "alice") ||
			strings.Contains(stored.Payload, api.BearerID("key")) || strings.Contains(stored.Payload, "private note") {
			t.Fatalf("unexpected queue envelope, err=%v", err)
		}
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestJobWorkerProcess$")
		cmd.Env = append(os.Environ(), fixture+"="+url, appKey+"="+key, mode+"="+action)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("worker: %s, %v", out, runErr)
		}
		if action == "revoke" {
			client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobDenied)
			client.GetJSON(taskResult + id).AssertConflict().AssertDontSee("processed")
		} else {
			client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobSucceeded)
			client.GetJSON(taskResult+id).AssertOK().AssertJSONPath("data.name", "processed")
		}
	}
	if h.calls.Load() != 0 {
		t.Fatal("handler ran in the web process")
	}
}
