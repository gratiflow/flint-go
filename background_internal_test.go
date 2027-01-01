//go:build !flintfast

package flint

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/workflow"
)

type drainingWorkflowStore struct {
	*workflow.MemoryStore
	started chan context.Context
	release chan struct{}
}

func (s *drainingWorkflowStore) Overdue(ctx context.Context, _ time.Time) ([]workflow.RunRecord, error) {
	select {
	case s.started <- ctx:
		<-s.release
	case <-s.release:
	}
	return nil, ctx.Err()
}

// Only the real HTTP lifecycle owns both app.Serve and app.Close.
func TestRunDrainsEmbeddedRecoveryBeforeClosingDatabase(t *testing.T) {
	store := &drainingWorkflowStore{
		MemoryStore: workflow.NewMemoryStore(),
		started:     make(chan context.Context),
		release:     make(chan struct{}),
	}
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()
	options := runTestOptions(t)
	options.WorkflowStore = store
	panel := New(Config{Authorize: denyRunTestPrincipal}, WithEmbeddedBackground(EmbeddedBackgroundConfig{
		IsolatedRecovery:    true,
		WorkflowRecovery:    new(true),
		RecoveryTaskTimeout: time.Minute,
		DrainTimeout:        10 * time.Millisecond,
	}))
	guard, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx, stop := context.WithCancel(guard)
	defer stop()
	httpStopped := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- panel.run(ctx, options, func(app *laravel.App, serving context.Context) error {
			defer close(httpStopped)
			return app.Serve(serving, "127.0.0.1:0")
		})
	}()
	var active context.Context
	select {
	case active = <-store.started:
	case err := <-finished:
		t.Fatalf("server exited before workflow recovery: %v", err)
	case <-guard.Done():
		t.Fatal("workflow recovery never started")
	}
	guardDeadline, _ := guard.Deadline()
	if deadline, ok := active.Deadline(); !ok || !deadline.After(guardDeadline) {
		t.Fatal("workflow recovery did not receive its own deadline")
	}
	writer := db.From(active).Pool()
	stop()
	for _, wait := range []<-chan struct{}{httpStopped, active.Done()} {
		select {
		case <-wait:
		case err := <-finished:
			t.Fatalf("application exited during recovery: %v", err)
		case <-guard.Done():
			t.Fatal("server shutdown did not cancel active recovery")
		}
	}
	if !errors.Is(active.Err(), context.Canceled) {
		t.Fatalf("draining task error = %v", active.Err())
	}
	if err := writer.PingContext(guard); err != nil {
		t.Fatalf("database closed before cancelled recovery returned: %v", err)
	}
	release()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-guard.Done():
		t.Fatal("server did not join the released recovery task")
	}
	if writer.PingContext(t.Context()) == nil {
		t.Fatal("database still open after shutdown")
	}
}
