//go:build !flintfast

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
)

const (
	jobFixture     = "FLINT_JOB_SQLITE"
	jobAppKey      = "FLINT_JOB_APP_KEY"
	jobAction      = "FLINT_JOB_ACTION"
	interruptedJob = 87
	restoreMarker  = "synthetic-private-restore-detail"
)

func (h *taskHost) bootWithQueue(t *testing.T, url, key string, cfg api.Config,
	connections map[string]queue.Connection,
) (*laraveltest.Client, *api.Server) {
	t.Helper()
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
	}), server
}

func seedJobQueue(t *testing.T, app *laraveltest.Client) {
	t.Helper()
	app.Command("migrate --force").AssertSuccessful()
	for _, sql := range []string{
		"CREATE TABLE articles (id INTEGER PRIMARY KEY, name TEXT, owner TEXT, status TEXT, note TEXT, budget TEXT, revision INTEGER)",
		"INSERT INTO articles VALUES (2,'Sketch','alice','draft','private note','private budget',1)",
	} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobRejectsSyncQueueOverride(t *testing.T) {
	h := newTasks(t)
	app, _ := h.bootWithQueue(t, "sqlite::memory:", crypt.GenerateKey(crypt.AES256CBC), h.config(),
		map[string]queue.Connection{"database": {Driver: queue.SyncDriver}})
	seedJobQueue(t, app)
	app.WithToken("key").PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusInternalServerError)
	if pending, err := h.store.Pending(app.Context(), 1); err != nil || len(pending) != 0 || h.calls.Load() != 0 {
		t.Fatalf("pending=%v, calls=%d, err=%v", pending, h.calls.Load(), err)
	}
}

func (h *taskHost) work(t *testing.T, url string) {
	t.Helper()
	action := os.Getenv(jobAction)
	cfg := h.config()
	wantCalls := int32(1)
	var advance time.Duration
	switch action {
	case "revoke":
		h.revoked.Store(true)
		wantCalls = 0
	case "legacy":
		cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
			// Stop after the durable claim, before either store can settle the delivery.
			os.Exit(interruptedJob) //nolint:revive // Only the disposable worker exits without cleanup.
			return api.Identity{}, nil
		}
	case "terminal":
		wantCalls = 0
		cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
			return api.Identity{}, errors.New(restoreMarker)
		}
	case "retry", "legacy-store":
		wantCalls = 0
		if action == "legacy-store" {
			cfg.Jobs.Store = legacyJobStore{store: h.store}
		}
		cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
			return api.Identity{}, access.ErrUnavailable
		}
	case "resume-legacy":
		// Expire both the queue reservation and the six-minute claim.
		advance = 7 * time.Minute
	case "resume-retry":
		advance = 30 * time.Second
	case "finish":
		// Process the initial delivery immediately.
	default:
		t.Fatalf("unexpected worker action %q", action)
	}
	worker, _ := h.bootWithQueue(t, url, os.Getenv(jobAppKey), cfg, nil)
	if advance > 0 {
		worker.Travel(advance)
	}
	command := "queue:work --stop-when-empty --max-jobs=2"
	if action == "retry" || action == "resume-retry" {
		command += " --queue=digests"
	}
	result := worker.Command(command).AssertSuccessful()
	output := result.Stdout + result.Stderr
	if strings.Contains(output, restoreMarker) {
		t.Fatal("restore error leaked into queue:work output")
	}
	if action == "resume-retry" && strings.Count(output, "flint.resource-api.job") != 2 {
		t.Fatal("queue:work did not process both deliveries")
	}
	if calls := h.calls.Load(); calls != wantCalls {
		t.Fatalf("%s: handler ran %d times, want %d", action, calls, wantCalls)
	}
}

func runJobWorker(t *testing.T, url, key, dir, action string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestJobWorkerProcess$")
	cmd.Env = append(os.Environ(), jobFixture+"="+url, jobAppKey+"="+key, jobAction+"="+action, "TMPDIR="+dir)
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), restoreMarker) {
		t.Fatal("restore error leaked into worker output")
	}
	if action == "legacy" {
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != interruptedJob {
			t.Fatalf("worker did not stop during restore: %s, %v", out, err)
		}
	} else if err != nil {
		t.Fatalf("%s worker: %s, %v", action, out, err)
	}
}

func assertJobEnvelope(t *testing.T, ctx context.Context, id, action string, attempts int) {
	t.Helper()
	type queued struct {
		Payload string `db:"payload"`
	}
	stored, err := db.Table("jobs").WhereEq("attempts", attempts).First[queued](ctx)
	if err != nil || !strings.Contains(stored.Payload, id) || strings.Contains(stored.Payload, "alice") ||
		strings.Contains(stored.Payload, api.BearerID("key")) || strings.Contains(stored.Payload, "private note") {
		t.Fatalf("unexpected queue envelope, err=%v", err)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	want := map[string]any{"id": id}
	if action != "legacy" {
		options := map[string]any{"tries": float64(2), "backoff": []any{"30s"}, "timeout": "5m0s"}
		if action == "retry" {
			options["queue"] = "digests"
		}
		want["options"] = options
	}
	if err = json.Unmarshal([]byte(stored.Payload), &envelope); err != nil || !reflect.DeepEqual(envelope.Data, want) {
		t.Fatalf("unexpected queue data for %s, err=%v", action, err)
	}
}

func (h *taskHost) assertFirstAttempt(t *testing.T, ctx context.Context, id, action string) {
	t.Helper()
	want := api.JobRunning
	delivery := db.Table("jobs").WhereEq("attempts", 1)
	if action == "retry" {
		want = api.JobQueued
		delivery = delivery.WhereNull("reserved_at")
	} else {
		delivery = delivery.WhereNotNull("reserved_at")
	}
	if n, err := delivery.Count(ctx); err != nil || n != 1 {
		t.Fatalf("%s: got %d matching deliveries after first attempt, err=%v", action, n, err)
	}
	job, err := h.store.Get(ctx, id)
	if err != nil || job.Status != want || job.Attempt != 1 || len(job.Result) != 0 {
		t.Fatalf("%s: status=%s attempt=%d err=%v", action, job.Status, job.Attempt, err)
	}
	assertJobEnvelope(t, ctx, id, action, 1)
}

func TestJobWorkerProcess(t *testing.T) {
	if url := os.Getenv(jobFixture); url != "" {
		newTasks(t).work(t, url)
		return
	}
	for _, action := range []string{"finish", "revoke", "legacy", "retry", "terminal", "legacy-store"} {
		t.Run(action, func(t *testing.T) { testJobDelivery(t, action) })
	}
}

func testJobDelivery(t *testing.T, action string) {
	t.Helper()
	h := newTasks(t)
	dir := t.TempDir()
	url := "sqlite://" + filepath.Join(dir, "queue.sqlite")
	key := crypt.GenerateKey(crypt.AES256CBC)
	cfg := h.config()
	if action == "retry" {
		cfg.Publications[0].Endpoints[0].Queue = "digests"
	}
	app, server := h.bootWithQueue(t, url, key, cfg, nil)
	seedJobQueue(t, app)
	ctx := app.Context()
	client := app.WithToken("key")
	id := client.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
	if action == "legacy" {
		if _, err := db.Exec(ctx, "UPDATE jobs SET payload = json_remove(payload, '$.data.options')"); err != nil {
			t.Fatal(err)
		}
	}
	assertJobEnvelope(t, ctx, id, action, 0)
	runJobWorker(t, url, key, dir, action)
	if action == "legacy" || action == "retry" {
		h.assertFirstAttempt(t, ctx, id, action)
		if action == "retry" {
			app.Travel(30 * time.Second)
			checkRetryDispatch(t, ctx, server, id)
		}
		runJobWorker(t, url, key, dir, "resume-"+action)
		job, err := h.store.Get(ctx, id)
		if err != nil || job.Attempt != 2 || job.Status != api.JobSucceeded {
			t.Fatalf("%s recovery: status=%s attempt=%d err=%v", action, job.Status, job.Attempt, err)
		}
	}
	if n, err := db.Table("jobs").Count(ctx); err != nil || n != 0 {
		t.Fatalf("%s: %d deliveries left, err=%v", action, n, err)
	}
	assertJobFailures(t, ctx, action)
	switch action {
	case "revoke":
		client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobDenied)
		client.GetJSON(taskResult + id).AssertConflict().AssertDontSee("processed")
	case "terminal":
		client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobFailed)
		client.GetJSON(taskResult + id).AssertConflict().AssertDontSee(restoreMarker)
	case "legacy-store":
		client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobRunning)
		if pending, err := h.store.Pending(ctx, 1); err != nil || len(pending) != 0 {
			t.Fatalf("lease did not prevent early redispatch: %v, %v", pending, err)
		}
	default:
		client.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobSucceeded)
		client.GetJSON(taskResult+id).AssertOK().AssertJSONPath("data.name", "processed")
	}
	if h.calls.Load() != 0 {
		t.Fatal("handler ran in the web process")
	}
}

func checkRetryDispatch(t *testing.T, ctx context.Context, server *api.Server, id string) {
	t.Helper()
	if err := server.RedispatchJobs(ctx, 1); err != nil {
		t.Fatal(err)
	}
	// Both the released attempt and the scheduler's new delivery are due.
	if n, err := db.Table("jobs").WhereEq("queue", "digests").Count(ctx); err != nil || n != 2 {
		t.Fatalf("expected two named deliveries, got %d, err=%v", n, err)
	}
	assertJobEnvelope(t, ctx, id, "retry", 0)
}

func assertJobFailures(t *testing.T, ctx context.Context, action string) {
	t.Helper()
	type failure struct {
		Message string `db:"error"`
	}
	rows, err := db.Table("failed_jobs").Select("error").Get[failure](ctx)
	if err != nil {
		t.Fatal(err)
	}
	if action == "terminal" {
		if len(rows) != 1 || rows[0].Message == "" || strings.Contains(rows[0].Message, restoreMarker) {
			t.Fatal("expected one redacted failed_jobs error")
		}
	} else if len(rows) != 0 {
		t.Fatalf("unexpected failed_jobs entries: %d", len(rows))
	}
}
