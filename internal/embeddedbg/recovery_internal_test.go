package embeddedbg

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.laravel.com/workflow"

	"github.com/gratiflow/flint-go/telemetry"
)

type recoveryLog struct {
	telemetry.NoopObserver
	mu     sync.Mutex
	events []telemetry.Event
}

func (l *recoveryLog) Observe(_ context.Context, e telemetry.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *recoveryLog) take() []telemetry.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.events
	l.events = nil
	return events
}

func (l *recoveryLog) requireOK(t *testing.T, names ...string) {
	t.Helper()
	want := make([]telemetry.Event, len(names))
	for i, name := range names {
		want[i] = telemetry.Event{Kind: "embedded_recovery", Name: name, Outcome: "ok"}
	}
	if got := l.take(); !slices.Equal(got, want) {
		t.Fatalf("recovery events = %v, want %v", got, want)
	}
}

func testWorkflows(t *testing.T) *workflow.Workflows {
	t.Helper()
	wf, err := workflow.New(workflow.Config{Store: workflow.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	return wf
}

func TestRecoveryOnStartupAndEveryTick(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                               string
		invites, workflows, ops, cancelled bool
		want                               []string
	}{
		{"all", true, true, true, false, []string{"invitations", "workflows", "operations"}},
		{"invitations", true, false, false, false, []string{"invitations"}},
		{"workflows", false, true, false, false, []string{"workflows"}},
		{"operations", false, false, true, false, []string{"operations"}},
		{"disabled", false, false, false, false, nil},
		{"cancelled", true, true, true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelled {
					cancel()
				}
				tasks := recoveryTasks{
					runInvites: tc.invites, invites: func(context.Context) error { return nil },
					runWF: tc.workflows, workflows: testWorkflows(t),
				}
				if tc.ops {
					tasks.maintainOp = func(context.Context) error { return nil }
				}
				var log recoveryLog
				go runRecoveryLoop(ctx, context.WithoutCancel(ctx), defaultRecoveryInterval, tasks, &log)
				synctest.Wait()
				log.requireOK(t, tc.want...)
				synctest.Sleep(defaultRecoveryInterval - time.Nanosecond)
				log.requireOK(t)
				synctest.Sleep(time.Nanosecond)
				log.requireOK(t, tc.want...)
				cancel()
				synctest.Sleep(defaultRecoveryInterval)
				log.requireOK(t)
			})
		})
	}
}

func TestSlowFailingRecoveryDoesNotOverlapOrSkipMaintenance(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var log recoveryLog
		var calls atomic.Int32
		tasks := recoveryTasks{
			runInvites: true,
			runWF:      true,
			workflows:  testWorkflows(t),
			invites: func(context.Context) error {
				calls.Add(1)
				time.Sleep(2 * time.Minute)
				return errors.New("invitation store unavailable")
			},
			maintainOp: func(context.Context) error { return nil },
		}
		go runRecoveryLoop(ctx, context.WithoutCancel(ctx), time.Minute, tasks, &log)
		synctest.Sleep(3*time.Minute - time.Nanosecond)
		want := []telemetry.Event{
			{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: 2 * time.Minute},
			{Kind: "embedded_recovery", Name: "workflows", Outcome: "ok"},
			{Kind: "embedded_recovery", Name: "operations", Outcome: "ok"},
		}
		if got := log.take(); calls.Load() != 1 || !slices.Equal(got, want) {
			t.Errorf("before first tick: calls = %d, events = %v", calls.Load(), got)
		}
		synctest.Sleep(time.Nanosecond)
		if calls.Load() != 2 {
			t.Errorf("after first tick: calls = %d, want 2", calls.Load())
		}
		cancel()
		synctest.Sleep(2 * time.Minute)
		if got := log.take(); !slices.Equal(got, want[:1]) {
			t.Fatalf("maintenance started after shutdown: %v", got)
		}
	})
}

func TestStartupRecoveryDrainsOnServerStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const timeout = 3 * time.Second
		var log recoveryLog
		host := Host{
			Observer: func(context.Context) telemetry.Observer { return &log },
			InvitationRecovery: func(context.Context) func(context.Context) error {
				return func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}
			},
		}
		start := time.Now()
		err := run(t.Context(), Config{DrainTimeout: timeout}, host, func(context.Context) error {
			synctest.Wait()
			return nil
		})
		want := telemetry.Event{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: timeout}
		if got := log.take(); err != nil || time.Since(start) != timeout || !slices.Equal(got, []telemetry.Event{want}) {
			t.Fatalf("shutdown after %v: err = %v, events = %v", time.Since(start), err, got)
		}
	})
}
