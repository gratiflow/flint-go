package api_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/jobstore"
	"github.com/gratiflow/flint-go/resource"
)

// Keep the original consumer contract explicit so adding a required method breaks this fixture.
type legacyJobStore struct {
	store *jobstore.Store
}

var (
	_ api.JobStore                        = legacyJobStore{}
	_ func(context.Context, string) error = api.Jobs{}.Dispatch
)

func (s legacyJobStore) Add(ctx context.Context, job api.Job) error {
	return s.store.Add(ctx, job)
}

func (s legacyJobStore) Get(ctx context.Context, id string) (api.Job, error) {
	return s.store.Get(ctx, id)
}

func (s legacyJobStore) Claim(ctx context.Context, id string, lease time.Duration) (api.Job, bool, error) {
	return s.store.Claim(ctx, id, lease)
}

func (s legacyJobStore) Finish(ctx context.Context, job api.Job) error {
	return s.store.Finish(ctx, job)
}

func (s legacyJobStore) Pending(ctx context.Context, limit int) ([]string, error) {
	return s.store.Pending(ctx, limit)
}

type retryTask struct {
	*taskHost
	app    *laraveltest.Client
	worker *api.Server
	id     string
	sent   []string
}

func (r *retryTask) boot(t *testing.T, cfg api.Config) {
	t.Helper()
	cfg.Jobs.Dispatch = func(_ context.Context, id string) error {
		r.sent = append(r.sent, id)
		return nil
	}
	r.app = newApp(t, cfg).TravelTo(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	if err := r.store.Migration().Run(r.app.Context()); err != nil {
		t.Fatal(err)
	}
	worker, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.worker = worker
}

func (r *retryTask) start(t *testing.T, cfg api.Config) {
	t.Helper()
	r.boot(t, cfg)
	r.enqueue(t)
}

func (r *retryTask) enqueue(t *testing.T) {
	t.Helper()
	r.id = r.app.WithToken("key").PostJSON(taskStart, map[string]string{"revision": "1"}).
		AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
	if !slices.Equal(r.sent, []string{r.id}) {
		t.Fatalf("initial dispatch %v", r.sent)
	}
	r.sent = nil
}

func (r *retryTask) run(t *testing.T, cause error, status string, attempt int64) {
	t.Helper()
	ctx := r.app.Context()
	if err := r.worker.RunJob(ctx, r.id); !errors.Is(err, cause) {
		t.Fatalf("RunJob: got %v, want %v", err, cause)
	}
	row, err := r.store.Get(ctx, r.id)
	if err != nil || row.Status != status || row.Attempt != attempt || (status != api.JobSucceeded && len(row.Result) != 0) {
		t.Fatalf("got %s attempt %d, %d result bytes, err %v; want %s attempt %d",
			row.Status, row.Attempt, len(row.Result), err, status, attempt)
	}
}

func (r *retryTask) dueAfter(t *testing.T, delay time.Duration, status string, attempt int64) {
	t.Helper()
	ctx := r.app.Context()
	r.run(t, nil, status, attempt)
	r.app.Travel(delay - time.Nanosecond)
	if err := r.worker.RedispatchJobs(ctx, 1); err != nil || len(r.sent) != 0 {
		t.Fatalf("early redispatch %v: %v", r.sent, err)
	}
	r.run(t, nil, status, attempt)
	r.app.Travel(time.Nanosecond)
	if err := r.worker.RedispatchJobs(ctx, 1); err != nil || !slices.Equal(r.sent, []string{r.id}) {
		t.Fatalf("due redispatch %v: %v", r.sent, err)
	}
	r.sent = nil
}

func TestJobRetryFromFailureOrLegacyLease(t *testing.T) {
	for _, mode := range []string{"recover", "revoke", "exhaust", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			r := &retryTask{taskHost: newTasks(t)}
			cfg := r.config()
			status, delay := api.JobQueued, 30*time.Second
			if mode == "legacy" {
				cfg.Jobs.Store = legacyJobStore{store: r.store}
				status, delay = api.JobRunning, 6*time.Minute-10*time.Second
			}
			restores := 0
			cfg.Jobs.Restore = func(ctx context.Context, owner api.JobOwner) (api.Identity, error) {
				restores++
				if restores == 1 {
					r.app.Travel(10 * time.Second)
					return api.Identity{}, access.ErrUnavailable
				}
				if mode == "exhaust" {
					return api.Identity{}, access.ErrUnavailable
				}
				return r.restore(ctx, owner)
			}
			r.start(t, cfg)
			r.run(t, access.ErrUnavailable, status, 1)
			r.dueAfter(t, delay, status, 1)
			var cause error
			want, calls := api.JobSucceeded, int32(1)
			switch mode {
			case "revoke":
				r.revoked.Store(true)
				want, calls = api.JobDenied, 0
			case "exhaust":
				cause, want, calls = access.ErrUnavailable, api.JobFailed, 0
			}
			r.run(t, cause, want, 2)
			r.app.Travel(time.Hour)
			r.run(t, nil, want, 2)
			if restores != 2 || r.calls.Load() != calls {
				t.Fatalf("restores %d, handler calls %d", restores, r.calls.Load())
			}
		})
	}
}

func TestJobRetryTerminalFailures(t *testing.T) {
	for _, mode := range []string{"denied", "handler", "disabled", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			r := &retryTask{taskHost: newTasks(t)}
			cfg := r.config()
			var cause error
			want, calls := api.JobFailed, int32(0)
			cfg.Jobs.Retry.ShouldRetry = func(context.Context, int64, error) bool {
				t.Error("terminal failure offered to retry callback")
				return true
			}
			switch mode {
			case "denied":
				want = api.JobDenied
				cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
					return api.Identity{}, resource.ErrForbidden
				}
			case "handler":
				calls = 1
				cfg.Publications[0].Endpoints[0].Handle = func(context.Context, api.Record) (map[string]any, error) {
					r.calls.Add(1)
					return nil, access.ErrUnavailable
				}
			case "disabled", "unknown":
				cause = errors.New("configuration error")
				cfg.Jobs.Retry = api.JobRetry{}
				if mode == "disabled" {
					cfg.Jobs.Retry.Tries = 1
					cause = access.ErrUnavailable
				}
				cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
					return api.Identity{}, cause
				}
			}
			r.start(t, cfg)
			r.run(t, cause, want, 1)
			r.app.Travel(time.Hour)
			r.run(t, nil, want, 1)
			if r.calls.Load() != calls {
				t.Fatalf("handler calls %d, want %d", r.calls.Load(), calls)
			}
		})
	}
}

func TestJobQueueRetrySnapshotAndJitter(t *testing.T) {
	r := &retryTask{taskHost: newTasks(t)}
	cfg := r.config()
	cfg.Jobs.Queue = "ordinary"
	cfg.Jobs.Retry.Tries = 1
	cfg.Publications[0].Endpoints[0].Queue = "digest"
	delays := []time.Duration{4 * time.Second, 8 * time.Second}
	cause := errors.New("directory offline")
	var decisions, jitters int64
	cfg.Jobs.Queues = map[string]api.JobRetry{"digest": {
		Tries: 3, Backoff: delays,
		ShouldRetry: func(_ context.Context, attempt int64, err error) bool {
			decisions++
			return attempt == decisions && errors.Is(err, cause)
		},
		RetryJitter: func(attempt int64, base time.Duration) time.Duration {
			jitters++
			if attempt != jitters {
				t.Errorf("jitter call %d for attempt %d", jitters, attempt)
			}
			if attempt == 1 {
				return time.Second
			}
			return base / 4
		},
	}}
	cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) { return api.Identity{}, cause }
	r.boot(t, cfg)
	delays[0], delays[1] = time.Hour, time.Hour
	delete(cfg.Jobs.Queues, "digest")
	r.enqueue(t)
	row, err := r.store.Get(r.app.Context(), r.id)
	if err != nil || row.Options.Queue != "digest" || row.Options.Tries != 3 ||
		!slices.Equal(row.Options.Backoff, []time.Duration{4 * time.Second, 8 * time.Second}) {
		t.Fatalf("queue snapshot %+v: %v", row.Options, err)
	}
	r.run(t, cause, api.JobQueued, 1)
	r.dueAfter(t, 5*time.Second, api.JobQueued, 1)
	r.run(t, cause, api.JobQueued, 2)
	r.dueAfter(t, 10*time.Second, api.JobQueued, 2)
	r.run(t, cause, api.JobFailed, 3)
	if decisions != 2 || jitters != 2 || r.calls.Load() != 0 {
		t.Fatalf("decisions %d, jitter %d, handler calls %d", decisions, jitters, r.calls.Load())
	}
}

type failingJobStore struct {
	api.JobStore
	claim, finish error
}

func (s failingJobStore) Claim(ctx context.Context, id string, lease time.Duration) (api.Job, bool, error) {
	if s.claim != nil {
		return api.Job{}, false, s.claim
	}
	return s.JobStore.Claim(ctx, id, lease)
}

func (s failingJobStore) Finish(context.Context, api.Job) error { return s.finish }

func TestJobRetryStorageFailures(t *testing.T) {
	r := &retryTask{taskHost: newTasks(t)}
	cfg := r.config()
	store := &failingJobStore{JobStore: r.store, claim: errors.New("claim failed"), finish: errors.New("finish failed")}
	cfg.Jobs.Store = store
	cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) {
		return api.Identity{}, resource.ErrForbidden
	}
	r.start(t, cfg)
	r.run(t, store.claim, api.JobQueued, 0)
	store.claim = nil
	r.run(t, store.finish, api.JobRunning, 1)
	r.dueAfter(t, 6*time.Minute, api.JobRunning, 1)
}

func TestJobRetryLostConnectionDuringBinding(t *testing.T) {
	r := &retryTask{taskHost: newTasks(t)}
	cfg := r.config()
	offline := false
	cause := errors.New("connection reset")
	cfg.Jobs.Binding = func(context.Context, string, string) (string, error) {
		if offline {
			return "", &db.QueryError{Failure: db.LostConnection, Err: cause}
		}
		return "tenant", nil
	}
	r.start(t, cfg)
	offline = true
	r.run(t, cause, api.JobQueued, 1)
	offline = false
	r.dueAfter(t, 30*time.Second, api.JobQueued, 1)
	r.run(t, nil, api.JobSucceeded, 2)
}

func TestJobQueueNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"a,b", "a\nb", "a\x00b", " jobs", strings.Repeat("q", 256)} {
		for _, set := range []func(*api.Config){
			func(cfg *api.Config) { cfg.Jobs.Queue = name },
			func(cfg *api.Config) { cfg.Jobs.Queues = map[string]api.JobRetry{name: {Tries: 1}} },
			func(cfg *api.Config) { cfg.Publications[0].Endpoints[0].Queue = name },
		} {
			cfg := newTasks(t).config()
			set(&cfg)
			if _, err := api.New(cfg); err == nil {
				t.Fatalf("accepted invalid queue name %q", name)
			}
		}
	}
	cfg := newTasks(t).config()
	cfg.Jobs.Queue = strings.Repeat("я", 255)
	if _, err := api.New(cfg); err != nil {
		t.Fatal(err)
	}
}
