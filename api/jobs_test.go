package api_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/cache"
	"github.com/gratiflow/flint-go/api/jobstore"
	"github.com/gratiflow/flint-go/resource"
)

const (
	taskBase   = "/api/workspace/2/-/"
	taskStart  = taskBase + "job-start.digest"
	taskResult = taskBase + "job-result.digest/"
	taskStatus = taskBase + "job-status.digest/"
)

type taskReceipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type taskHost struct {
	store       *jobstore.Store
	calls       atomic.Int32
	guest       atomic.Bool
	revoked     atomic.Bool
	hidden      atomic.Bool
	unavailable atomic.Bool
}

func newTasks(t *testing.T) *taskHost {
	t.Helper()
	store, err := jobstore.New("private_jobs")
	if err != nil {
		t.Fatal(err)
	}
	return &taskHost{store: store}
}

func taskIdentity(key, app string) api.Identity {
	return api.Identity{
		Principal: flint.Principal{Namespace: "users", Subject: "alice"},
		Scopes:    []string{"process"}, CredentialID: api.BearerID(key), ApplicationID: app,
	}
}

func (h *taskHost) restore(ctx context.Context, owner api.JobOwner) (api.Identity, error) {
	if h.revoked.Load() || !api.RequiresFreshDecision(ctx) {
		return api.Identity{}, resource.ErrForbidden
	}
	if owner.GuestID != "" {
		if !h.guest.Load() || api.Visitor(ctx) != owner.GuestID {
			return api.Identity{}, resource.ErrForbidden
		}
		return api.Identity{}, nil
	}
	return taskIdentity("key", "reader"), nil
}

func (h *taskHost) config() api.Config {
	cfg := commands(
		api.Endpoint{Kind: api.JobStart, Key: "digest", Fields: []string{"name", "note"}, Handle: h.compute},
		api.Endpoint{Kind: api.JobStatus, Key: "digest"},
		api.Endpoint{Kind: api.JobResult, Key: "digest", Fields: []string{"name"}},
	)
	cfg.Jobs = &api.Jobs{Store: h.store, Version: "v1", Restore: h.restore, Dispatch: func(context.Context, string) error {
		return errors.New("queue down")
	}}
	p := &cfg.Publications[0]
	p.Authenticate = func(r *web.Request) (api.Identity, error) {
		app := "reader"
		if r.Header.Get("X-App") == "changed" {
			app = "other"
		}
		if r.BearerToken() == "" {
			return api.Identity{}, api.ErrUnauthenticated
		}
		return taskIdentity(r.BearerToken(), app), nil
	}
	p.Authorize = func(ctx context.Context, _ api.Operation) error {
		if !api.RequiresFreshDecision(ctx) {
			return resource.ErrForbidden
		}
		if caller, ok := api.Current(ctx); ok && slices.Contains(caller.Scopes, "process") {
			return nil
		}
		if h.guest.Load() && api.Visitor(ctx) != "" {
			return nil
		}
		return resource.ErrForbidden
	}
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		if h.unavailable.Load() {
			return &api.Restrictions{Disabled: true}, nil
		}
		if h.hidden.Load() {
			return &api.Restrictions{Fields: map[api.Operation][]string{
				p.Endpoints[0].Operation(): {"name"},
			}}, nil
		}
		return &api.Restrictions{}, nil
	}
	return cfg
}

func (h *taskHost) compute(ctx context.Context, row api.Record) (map[string]any, error) {
	h.calls.Add(1)
	if row.JobID == "" || row.ID != "2" || row.Revision != "1" || api.PublicationName(ctx) != "workspace" ||
		row.Values["name"] != "Sketch" || row.Values["budget"] != nil || !api.RequiresFreshDecision(ctx) {
		return nil, errors.New("unverified job")
	}
	return map[string]any{"name": "processed", "note": "internal result"}, nil
}

func TestJobRecoveryAndOwnership(t *testing.T) {
	h := newTasks(t)
	cfg := h.config()
	other := cfg.Publications[0]
	other.Name, other.Path = "second", "/second"
	cfg.Publications = append(cfg.Publications, other)
	app := newApp(t, cfg)
	ctx := app.Context()
	if err := h.store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	c := app.WithToken("key")
	c.PostJSON(taskStart, map[string]string{"revision": "3"}).AssertConflict()
	receipt := c.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]()
	if len(receipt.ID) != 32 || receipt.Status != api.JobQueued {
		t.Fatal(receipt)
	}
	id := receipt.ID
	c.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobQueued)
	c.GetJSON(taskResult + id).AssertConflict()
	c.GetJSON("/api/second/2/-/job-result.digest/" + id).AssertNotFound()
	app.WithToken("other").GetJSON(taskStatus + id).AssertNotFound()
	c.WithHeader("X-App", "changed").GetJSON(taskResult + id).AssertNotFound()
	var retried string
	cfg.Jobs.Dispatch = func(_ context.Context, id string) error { retried = id; return nil }
	worker, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = worker.RedispatchJobs(ctx, 3); err != nil || retried != id {
		t.Fatalf("redispatch: %s, %v", retried, err)
	}
	for range 2 {
		if err = worker.RunJob(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if h.calls.Load() != 1 {
		t.Fatal("duplicate execution")
	}
	c.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobSucceeded).AssertDontSee("processed")
	c.GetJSON(taskResult+id).AssertOK().AssertJSONPath("data.name", "processed").AssertDontSee("internal result")
	app.WithToken("other").GetJSON(taskResult + id).AssertNotFound()
	h.hidden.Store(true)
	c.GetJSON(taskResult + id).AssertForbidden().AssertDontSee("processed")
	h.hidden.Store(false)
	h.unavailable.Store(true)
	c.GetJSON(taskResult + id).AssertForbidden()
}

func TestJobRechecksAtExecution(t *testing.T) {
	for _, mode := range []string{"revoke", "disable", "field", "version", "replace-owner", "remove"} {
		t.Run(mode, func(t *testing.T) {
			h := newTasks(t)
			cfg := h.config()
			app := newApp(t, cfg)
			ctx := app.Context()
			if err := h.store.Migration().Run(ctx); err != nil {
				t.Fatal(err)
			}
			id := app.WithToken("key").PostJSON(taskStart, map[string]string{"revision": "1"}).
				AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
			switch mode {
			case "revoke":
				h.revoked.Store(true)
			case "disable":
				h.unavailable.Store(true)
			case "field":
				h.hidden.Store(true)
			case "version":
				cfg.Jobs.Version = "v2"
			case "replace-owner":
				cfg.Jobs.Restore = func(context.Context, api.JobOwner) (api.Identity, error) { return taskIdentity("key", "other"), nil }
			case "remove":
				cfg.Jobs = nil
				cfg.Publications[0].Endpoints = nil
			}
			worker, err := api.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			err = worker.RunJob(ctx, id)
			if mode == "remove" {
				if !errors.Is(err, resource.ErrForbidden) {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			row, err := h.store.Get(ctx, id)
			if err != nil || len(row.Result) != 0 || h.calls.Load() != 0 || (mode != "remove" && row.Status != api.JobDenied) {
				t.Fatalf("job %s, calls %d, err %v", row.Status, h.calls.Load(), err)
			}
		})
	}
}

func TestJobGuestsNeedAnIsolatedVisitor(t *testing.T) {
	h := newTasks(t)
	h.guest.Store(true)
	cfg := h.config()
	p := &cfg.Publications[0]
	for _, ep := range p.Endpoints {
		p.Guest = append(p.Guest, ep.Operation())
	}
	if _, err := api.New(cfg); err == nil {
		t.Fatal("opened shared guest results")
	}
	var denied api.Operation
	p.Decide = func(ctx context.Context, op api.Operation, caller api.Identity) ([]*api.Restrictions, error) {
		if caller.Principal.Valid() {
			return []*api.Restrictions{{}}, nil
		}
		if api.Visitor(ctx) == "" || api.PublicationName(ctx) != p.Name || !api.RequiresFreshDecision(ctx) {
			return nil, resource.ErrForbidden
		}
		return []*api.Restrictions{{Guest: []api.Operation{op}, Disabled: op == denied}}, nil
	}
	p.GuestID = func(r *web.Request) (string, error) { return r.Header.Get("X-Test-Visitor"), nil }
	res := articles()
	res.Scope = flint.AllRows[article]
	cfg.Resources[0] = flint.Model(res)
	app := newApp(t, cfg)
	ctx := app.Context()
	if err := h.store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"revision": "1"}
	app.PostJSON(taskStart, body).AssertForbidden()
	c := app.WithHeader("X-Test-Visitor", "a")
	id := c.PostJSON(taskStart, body).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
	worker, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = worker.RunJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	c.GetJSON(taskResult+id).AssertOK().AssertJSONPath("data.name", "processed")
	for _, path := range []string{taskResult, taskStatus} {
		c.GetJSON(path + id).AssertOK()
		denied = p.Endpoints[0].Operation()
		c.GetJSON(path + id).AssertForbidden()
		denied = ""
		app.WithHeader("X-Test-Visitor", "b").GetJSON(path + id).AssertNotFound()
		app.WithToken("key").GetJSON(path + id).AssertNotFound()
	}
	denied = p.Endpoints[1].Operation()
	c.GetJSON(taskStatus + id).AssertForbidden()
	c.GetJSON(taskResult + id).AssertOK()
	denied = p.Endpoints[2].Operation()
	c.GetJSON(taskStatus + id).AssertOK()
	c.GetJSON(taskResult + id).AssertForbidden()
}

func TestJobsBypassCachedAccess(t *testing.T) {
	h := newTasks(t)
	cfg := h.config()
	p := &cfg.Publications[0]
	denied := false
	c, err := cache.New(t.Context(), cache.Config{
		Strategy: cache.ARC, Capacity: 8, MaxAge: time.Minute, Publication: p.Name, Settings: cfg.Settings,
		Rights: func(_ context.Context, _ api.Operation, _ api.Identity) (cache.Rights, error) {
			return cache.Rights{Limits: &api.Restrictions{Disabled: denied}, ObservedAt: time.Now()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p.Decide = c.Decide
	app := newApp(t, cfg)
	ctx := app.Context()
	if err = h.store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	caller := app.WithToken("key")
	id := caller.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
	worker, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	denied = true
	if err = worker.RunJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if h.calls.Load() != 0 {
		t.Fatal("used stale approval")
	}
	caller.GetJSON(taskStatus + id).AssertStatus(http.StatusForbidden)
}

func TestJobRejectsReplacementAtSameRevision(t *testing.T) {
	for _, mode := range []string{"values", "generation"} {
		t.Run(mode, func(t *testing.T) {
			h := newTasks(t)
			cfg := h.config()
			generation := "tenant-a"
			if mode == "generation" {
				cfg.Jobs.Binding = func(context.Context, string, string) (string, error) { return generation, nil }
			}
			app := newApp(t, cfg)
			ctx := app.Context()
			if err := h.store.Migration().Run(ctx); err != nil {
				t.Fatal(err)
			}
			worker, err := api.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			c := app.WithToken("key")
			start := func() string {
				return c.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
			}
			finished, pending := start(), start()
			if err = worker.RunJob(ctx, finished); err != nil {
				t.Fatal(err)
			}
			c.GetJSON(taskResult + finished).AssertOK()
			if mode == "generation" {
				generation = "tenant-b"
			} else if _, err = db.Exec(ctx, "UPDATE articles SET note='different row' WHERE id=2"); err != nil {
				t.Fatal(err)
			}
			c.GetJSON(taskStatus + finished).AssertConflict()
			c.GetJSON(taskResult + finished).AssertConflict().AssertDontSee("processed")
			if err = worker.RunJob(ctx, pending); err != nil {
				t.Fatal(err)
			}
			job, err := h.store.Get(ctx, pending)
			if err != nil || job.Status != api.JobDenied || h.calls.Load() != 1 {
				t.Fatalf("job %s, calls %d, err %v", job.Status, h.calls.Load(), err)
			}
		})
	}
}

func TestJobRejectsInvalidHandlerResults(t *testing.T) {
	h := newTasks(t)
	cfg := h.config()
	var result map[string]any
	cfg.Publications[0].Endpoints[0].Handle = func(context.Context, api.Record) (map[string]any, error) {
		return result, nil
	}
	app := newApp(t, cfg)
	ctx := app.Context()
	if err := h.store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	worker, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := app.WithToken("key")
	for _, values := range []map[string]any{nil, {"budget": "unexpected"}, {"name": strings.Repeat("a", 1<<20)}} {
		result = values
		id := c.PostJSON(taskStart, map[string]string{"revision": "1"}).AssertStatus(http.StatusAccepted).JSON[taskReceipt]().ID
		if err = worker.RunJob(ctx, id); err != nil {
			t.Fatal(err)
		}
		c.GetJSON(taskStatus+id).AssertOK().AssertJSONPath("status", api.JobFailed)
		c.GetJSON(taskResult + id).AssertConflict()
		row, err := h.store.Get(ctx, id)
		if err != nil || len(row.Result) != 0 {
			t.Fatalf("saved %d bytes from a rejected result, err=%v", len(row.Result), err)
		}
	}
}
