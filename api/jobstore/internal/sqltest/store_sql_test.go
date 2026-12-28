//go:build !flintfast

package sqltest_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/jobstore"
	"github.com/gratiflow/flint-go/resource"
)

const (
	first  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	second = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	third  = "cccccccccccccccccccccccccccccccc"
)

type database struct {
	driver          db.Driver
	dialect         db.Dialect
	url, table, key string
}

func TestJobStoreSQLDialects(t *testing.T) {
	for _, tc := range []struct {
		name, variable string
		driver         db.Driver
		dialect        db.Dialect
	}{
		{"sqlite", "", sqlite.Driver, db.SQLite},
		{"postgres", "FLINT_TEST_RESOURCE_POSTGRES_URL", postgres.Driver, db.Postgres},
		{"mysql", "FLINT_TEST_RESOURCE_MYSQL_URL", mysql.Driver, db.MySQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := os.Getenv(tc.variable)
			if tc.dialect == db.SQLite {
				url = "sqlite://" + filepath.Join(t.TempDir(), "jobs.sqlite")
			} else if url == "" {
				t.Skip("set " + tc.variable + " to a disposable database")
			}
			d := database{
				driver: tc.driver, dialect: tc.dialect, url: url, key: crypt.GenerateKey(crypt.AES256CBC),
				table: fmt.Sprintf("jobs_%d", time.Now().UnixNano()),
			}
			t.Run("leases", d.leases)
			retries := d
			retries.table += "_retry"
			t.Run("defer", retries.deferAttempt)
			d.table += "_secret"
			t.Run("encryption", d.encryption)
			d.table += "_tx"
			t.Run("transaction", d.transaction)
			d.table += "_dispatch"
			t.Run("dispatch", d.dispatch)
			d.table = strings.Repeat("j", 51-len(d.table)) + d.table
			t.Run("parallel", d.parallelDispatch)
		})
	}
}

type host struct {
	*jobstore.Store
	app *laraveltest.Client
}

func (d database) open(t *testing.T) *host {
	t.Helper()
	s, err := jobstore.New(d.table)
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": d.key, "DATABASE_URL": d.url,
		}),
		Drivers: []db.Driver{d.driver}, Migrations: []db.Migration{s.Migration()},
	})
	if got := db.From(app.Context()).Dialect(); got != d.dialect {
		t.Fatalf("connected to %v, want %v", got, d.dialect)
	}
	app.Command("migrate --force").AssertSuccessful()
	app.TravelTo(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	return &host{s, app}
}

func queued(id string) api.Job {
	return api.Job{
		ID: id, Status: api.JobQueued, Resource: "private-customers", Owner: api.JobOwner{CredentialID: "private-client"},
		Fields: []string{"private-note"},
	}
}

func (h *host) pending(t *testing.T, limit int, want ...string) {
	t.Helper()
	got, err := h.Pending(h.app.Context(), limit)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("pending=%v, want %v: %v", got, want, err)
	}
}

func (h *host) noClaim(t *testing.T, id string) {
	t.Helper()
	if got, ok, err := h.Claim(h.app.Context(), id, time.Minute); err != nil || ok || got.ID != "" {
		t.Fatalf("unexpected claim %t: %v", ok, err)
	}
}

func raceClaim(t *testing.T, a, b *host, attempt int64) api.Job {
	t.Helper()
	type result struct {
		job api.Job
		ok  bool
		err error
	}
	start := make(chan struct{})
	out := make(chan result, 2)
	for _, h := range []*host{a, b} {
		go func() {
			<-start
			job, ok, err := h.Claim(h.app.Context(), first, time.Minute)
			out <- result{job, ok, err}
		}()
	}
	close(start)
	one, two := <-out, <-out
	if !one.ok {
		one, two = two, one
	}
	want := queued(first)
	want.Status, want.Attempt = api.JobRunning, attempt
	if one.err != nil || two.err != nil || !one.ok || two.ok || !reflect.DeepEqual(one.job, want) || two.job.ID != "" {
		t.Fatalf("expected one winner for attempt %d, got %t, %t: %v, %v", attempt, one.ok, two.ok, one.err, two.err)
	}
	return one.job
}

func (d database) abandon(t *testing.T) api.Job {
	t.Helper()
	a, b := d.open(t), d.open(t)
	ctx := a.app.Context()
	if _, err := a.Get(ctx, first); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("missing job: %v", err)
	}
	a.noClaim(t, first)
	if err := a.Add(ctx, queued(first)); err != nil {
		t.Fatal(err)
	}
	duplicate := queued(first)
	duplicate.Owner.CredentialID = "other"
	if err := b.Add(b.app.Context(), duplicate); err == nil {
		t.Fatal("replaced queued job")
	}
	b.noClaim(t, strings.ToUpper(first))
	b.app.Travel(-time.Second)
	b.pending(t, 1, first)
	b.app.Travel(time.Second)
	if _, ok, err := a.Claim(ctx, first, 0); err == nil || ok {
		t.Fatal("accepted empty lease")
	}
	a.pending(t, 1, first)
	stale := raceClaim(t, a, b, 1)
	stale.Status = api.JobFailed
	a.app.Travel(time.Minute - time.Nanosecond)
	a.noClaim(t, first)
	a.pending(t, 1)
	return stale
}

func (d database) leases(t *testing.T) {
	var stale api.Job
	// Subtest cleanup closes both applications and their database connections.
	if !t.Run("before-restart", func(t *testing.T) {
		stale = d.abandon(t)
	}) || stale.ID == "" {
		t.Fatal("expected a committed attempt before restart")
	}
	a, b := d.open(t), d.open(t)
	a.app.Travel(time.Minute)
	b.app.Travel(time.Minute)
	ctx := a.app.Context()
	if err := a.Finish(ctx, stale); err == nil {
		t.Fatal("finished an expired lease before recovery")
	}
	b.pending(t, 1, first)
	current := raceClaim(t, a, b, 2)
	if err := a.Finish(ctx, stale); err == nil {
		t.Fatal("finished another worker's attempt")
	}
	if err := a.Finish(ctx, current); err == nil {
		t.Fatal("accepted a non-terminal finish")
	}
	current.Status, current.Result = api.JobSucceeded, bytes.Repeat([]byte("private-result"), 8192)
	edited := current
	edited.Fields = []string{"different"}
	if err := a.Finish(ctx, edited); err == nil {
		t.Fatal("accepted a changed command")
	}
	if err := a.Finish(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err := b.Finish(b.app.Context(), current); err == nil {
		t.Fatal("finished twice")
	}
	restarted := d.open(t)
	restarted.app.Travel(2 * time.Minute)
	restarted.noClaim(t, first)
	restarted.pending(t, 1)
	if got, err := restarted.Get(restarted.app.Context(), first); err != nil || !reflect.DeepEqual(got, current) {
		t.Fatalf("lost completed job after restart: %v", err)
	}
	d.checkCiphertext(t, ctx, current)
}

func (d database) deferAttempt(t *testing.T) {
	a := d.open(t)
	ctx := a.app.Context()
	a.app.Travel(time.Second) // The producer's clock is ahead of the worker.
	if err := a.Add(ctx, queued(first)); err != nil {
		t.Fatal(err)
	}
	a.app.Travel(-time.Second)
	a.pending(t, 1, first)
	job, ok, err := a.Claim(ctx, first, 6*time.Minute)
	if err != nil || !ok || job.Attempt != 1 {
		t.Fatalf("initial claim: %v", err)
	}
	a.app.Travel(10 * time.Second)
	checkInvalidDeferrals(t, a, job)
	if err := a.Defer(ctx, job, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	want := job
	want.Status = api.JobQueued
	d.checkCiphertext(t, ctx, want)
	checkStaleAttempt(t, a, job)

	// An independent worker sees the retry at 12:00:40, even though the
	// original lease would have lasted until 12:06:00.
	b := d.open(t)
	b.app.Travel(40*time.Second - time.Nanosecond)
	b.pending(t, 1)
	b.noClaim(t, first)
	if got, err := b.Get(b.app.Context(), first); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("lost deferred job: %v", err)
	}
	b.app.Travel(time.Nanosecond)
	a.app.Travel(30 * time.Second)
	b.pending(t, 1, first)
	current := raceClaim(t, a, b, 2)
	checkStaleAttempt(t, a, job)
	if err := a.Defer(ctx, current, 0); err != nil {
		t.Fatal(err)
	}
	b.pending(t, 1, first)
	current = raceClaim(t, a, b, 3)
	a.app.Travel(time.Minute)
	checkStaleAttempt(t, a, current)
	a.pending(t, 1, first)
}

func checkStaleAttempt(t *testing.T, h *host, job api.Job) {
	t.Helper()
	ctx := h.app.Context()
	if err := h.Defer(ctx, job, time.Hour); err == nil {
		t.Fatal("deferred a stale attempt")
	}
	job.Status = api.JobFailed
	if err := h.Finish(ctx, job); err == nil {
		t.Fatal("finished a stale attempt")
	}
}

func checkInvalidDeferrals(t *testing.T, h *host, job api.Job) {
	t.Helper()
	ctx := h.app.Context()
	for _, delay := range []time.Duration{-1, 1<<63 - 1} {
		if err := h.Defer(ctx, job, delay); err == nil {
			t.Fatalf("accepted invalid delay %v", delay)
		}
	}
	for _, edit := range []func(*api.Job){
		func(j *api.Job) { j.Status = api.JobQueued },
		func(j *api.Job) { j.Owner.CredentialID = "other" },
		func(j *api.Job) { j.Result = []byte("unexpected") },
	} {
		changed := job
		edit(&changed)
		if err := h.Defer(ctx, changed, time.Second); err == nil {
			t.Fatal("deferred a modified attempt")
		}
	}
	stop := errors.New("rollback deferral")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if err := h.Defer(tx, job, time.Hour); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
}

func (d database) checkCiphertext(t *testing.T, ctx context.Context, job api.Job) string {
	t.Helper()
	raw, err := db.Table(d.table).WhereEq("id", job.ID).Value[string](ctx, "payload")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "private-") {
		t.Fatal("payload contains cleartext")
	}
	decrypted, err := crypt.Decrypt[struct {
		Job api.Job `json:"job"`
	}](ctx, raw)
	if err != nil || !reflect.DeepEqual(decrypted.Job, job) {
		t.Fatalf("encrypted payload did not round-trip: %v", err)
	}
	return raw
}

func (d database) encryption(t *testing.T) {
	h := d.open(t)
	ctx := h.app.Context()
	for _, id := range []string{first, second} {
		if err := h.Add(ctx, queued(id)); err != nil {
			t.Fatal(err)
		}
	}
	h.pending(t, 1, first)
	h.pending(t, 2, first, second)
	wrong := d
	wrong.key = crypt.GenerateKey(crypt.AES256CBC)
	other := wrong.open(t)
	if _, ok, err := other.Claim(other.app.Context(), first, time.Minute); ok || err == nil {
		t.Fatal("claimed with another app key")
	}
	h.pending(t, 2, first, second)
	raw := d.checkCiphertext(t, ctx, queued(first))
	if _, err := db.Table(d.table).WhereEq("id", second).Update(ctx, db.Values{"payload": raw}); err != nil {
		t.Fatal(err)
	}
	if job, err := h.Get(ctx, second); err == nil || job.ID != "" || strings.Contains(err.Error(), "private-") {
		t.Fatal("accepted a ciphertext copied from another job or leaked its content")
	}
	if _, err := db.Table(d.table).WhereEq("id", first).Update(ctx, db.Values{"attempt": 9}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := h.Claim(ctx, first, time.Minute); ok || err == nil {
		t.Fatal("claimed after a metadata change")
	}
}

func (d database) transaction(t *testing.T) {
	h := d.open(t)
	ctx := h.app.Context()
	if err := h.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, job := range []api.Job{
		{ID: strings.ToUpper(first), Status: api.JobQueued},
		{ID: first, Status: api.JobRunning},
		{ID: first, Status: api.JobQueued, Attempt: 1},
		{ID: first, Status: api.JobQueued, Result: []byte("old")},
	} {
		if err := h.Add(ctx, job); err == nil {
			t.Fatal("accepted invalid initial state")
		}
	}
	if _, err := h.Pending(ctx, 0); err == nil {
		t.Fatal("expected invalid limit to fail")
	}
	if err := h.Add(ctx, queued(first)); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("rollback")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, ok, err := h.Claim(tx, first, time.Minute); err != nil {
			return err
		} else if !ok {
			return errors.New("claim in transaction failed")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok, err := h.Claim(cancelled, first, time.Minute); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled claim: %v", err)
	}
	h.pending(t, 1, first)
	for i, terminal := range []string{api.JobDenied, api.JobFailed} {
		id := first
		if i == 1 {
			id = second
			if err := h.Add(ctx, queued(id)); err != nil {
				t.Fatal(err)
			}
		}
		got, ok, err := h.Claim(ctx, id, time.Minute)
		if !ok || err != nil || got.Attempt != 1 {
			t.Fatalf("expected first claim: %v", err)
		}
		got.Status = terminal
		if err := h.Finish(ctx, got); err != nil {
			t.Fatal(err)
		}
		h.noClaim(t, id)
	}
	h.pending(t, 2)
}

func (d database) dispatch(t *testing.T) {
	if !t.Run("before-restart", func(t *testing.T) {
		old := d
		old.key = crypt.GenerateKey(crypt.AES256CBC)
		producer := old.open(t)
		if err := producer.Add(producer.app.Context(), queued(first)); err != nil {
			t.Fatal(err)
		}
		worker := d.open(t)
		ctx := worker.app.Context()
		if err := worker.Add(ctx, queued(second)); err != nil {
			t.Fatal(err)
		}
		// Resume migration with an existing populated jobs table and index.
		if err := schema.DropIfExists(ctx, d.table+"_pending"); err != nil {
			t.Fatal(err)
		}
		if err := worker.Migration().Run(ctx); err != nil {
			t.Fatal(err)
		}
		worker.pending(t, 1, first)
		if _, ok, err := worker.Claim(ctx, first, time.Minute); err == nil || ok {
			t.Fatal("expected unavailable key to prevent delivery")
		}
		if err := worker.Migration().Run(ctx); err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}

	h := d.open(t)
	ctx := h.app.Context()
	h.pending(t, 1, second)
	job, ok, err := h.Claim(ctx, second, time.Minute)
	if err != nil || !ok || job.Attempt != 1 {
		t.Fatalf("later job was not claimable: %v", err)
	}
	h.pending(t, 1, first)
	job.Status = api.JobSucceeded
	if err := h.Finish(ctx, job); err != nil {
		t.Fatal(err)
	}
	h.pending(t, 2, first)
}

func (d database) parallelDispatch(t *testing.T) {
	a, b := d.open(t), d.open(t)
	ctx := a.app.Context()
	// Equal times order by ID, even when the larger ID arrived first.
	for _, id := range []string{second, first} {
		if err := a.Add(ctx, queued(id)); err != nil {
			t.Fatal(err)
		}
	}
	stop := errors.New("rollback pending")
	err := db.Transaction(ctx, func(tx context.Context) error {
		ids, err := a.Pending(tx, 1)
		if err != nil || !slices.Equal(ids, []string{first}) {
			return fmt.Errorf("pending in transaction %v: %w", ids, err)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	a.pending(t, 1, first)
	a.app.Travel(time.Second)
	if err := a.Add(ctx, queued(third)); err != nil {
		t.Fatal(err)
	}
	// A failed dispatcher can't strand a later ID, and arrivals during a
	// pass can't postpone the next retry indefinitely.
	b.pending(t, 1, second)
	a.pending(t, 1, first)
	racePending(t, a, b)
	// A wrapped batch stays sorted and contains no duplicates.
	a.pending(t, 2, first, second)
	b.pending(t, 2, first, third)
	a.pending(t, 4, first, second, third)
	for _, id := range []string{first, second, third} {
		if got, err := b.Get(b.app.Context(), id); err != nil || !reflect.DeepEqual(got, queued(id)) {
			t.Fatalf("scan modified unclaimed job %s: %v", id, err)
		}
	}
}

func racePending(t *testing.T, a, b *host) {
	t.Helper()
	type result struct {
		ids []string
		err error
	}
	start := make(chan struct{})
	out := make(chan result, 2)
	for _, h := range []*host{a, b} {
		go func() {
			<-start
			ids, err := h.Pending(h.app.Context(), 1)
			out <- result{ids, err}
		}()
	}
	close(start)
	one, two := <-out, <-out
	if one.err != nil || two.err != nil {
		t.Fatalf("parallel scans failed: %v, %v", one.err, two.err)
	}
	got := slices.Concat(one.ids, two.ids)
	slices.Sort(got)
	if len(one.ids) != 1 || len(two.ids) != 1 || !slices.Equal(got, []string{second, third}) {
		t.Fatalf("parallel dispatchers returned %v and %v", one.ids, two.ids)
	}
}
