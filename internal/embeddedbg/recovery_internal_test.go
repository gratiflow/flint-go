package embeddedbg

import (
	"context"
	"errors"
	"slices"
	"strings"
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

func (l *recoveryLog) host(invites func(context.Context) error) Host {
	return Host{
		Observer:           func(context.Context) telemetry.Observer { return l },
		InvitationRecovery: func(context.Context) func(context.Context) error { return invites },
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

func TestWorkflowRecoverySelection(t *testing.T) {
	t.Parallel()
	database, err := workflow.New(workflow.Config{Store: new(workflow.DatabaseStore)})
	if err != nil {
		t.Fatal(err)
	}
	memory := testWorkflows(t)
	for _, tc := range []struct {
		name   string
		engine *workflow.Workflows
		flag   *bool
		want   int
	}{
		{"missing engine", nil, new(true), 0},
		{"memory default", memory, nil, 0},
		{"memory enabled", memory, new(true), 1},
		{"database default", database, nil, 1},
		{"database disabled", database, new(false), 0},
	} {
		if got := recoveryTasks(nil, tc.engine, tc.flag, nil); len(got) != tc.want {
			t.Errorf("%s: got %d tasks, want %d", tc.name, len(got), tc.want)
		}
	}
}

func TestRecoveryDisabledOrAlreadyCancelled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		enabled, cancelled bool
	}{{false, false}, {true, true}} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			var log recoveryLog
			host := log.host(func(context.Context) error {
				t.Error("unexpected invitation recovery")
				return nil
			})
			host.OperationsMaintenance = func(context.Context) (string, string, func(context.Context) error, bool) {
				t.Error("resolved disabled operations maintenance")
				return "", "", nil, false
			}
			cfg := Config{IsolatedRecovery: true, InviteRecovery: new(tc.enabled)}
			mod := Module(cfg, host)
			*cfg.InviteRecovery = true // The module owns a snapshot of the explicit setting.
			want := errors.New("serve failed")
			err := mod.ServerRuntime(ctx, func(context.Context) error {
				synctest.Sleep(time.Minute)
				return want
			})
			if !errors.Is(err, want) {
				t.Fatalf("server error = %v, want %v", err, want)
			}
			log.requireOK(t)
		})
	}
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
				var invites, maintain func(context.Context) error
				if tc.invites {
					invites = func(context.Context) error { return nil }
				}
				if tc.ops {
					maintain = func(context.Context) error { return nil }
				}
				tasks := recoveryTasks(invites, testWorkflows(t), &tc.workflows, maintain)
				var log recoveryLog
				var wg sync.WaitGroup
				startRecovery(ctx, context.WithoutCancel(ctx), Config{}, tasks, &log, &wg)
				synctest.Wait()
				log.requireOK(t, tc.want...)
				synctest.Sleep(time.Minute - time.Nanosecond)
				log.requireOK(t)
				synctest.Sleep(time.Nanosecond)
				log.requireOK(t, tc.want...)
				cancel()
				wg.Wait()
				synctest.Sleep(time.Minute)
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
		release := make(chan struct{})
		invites := func(context.Context) error {
			calls.Add(1)
			<-release
			return errors.New("invitation store unavailable")
		}
		tasks := recoveryTasks(invites, testWorkflows(t), new(true), func(context.Context) error { return nil })
		var wg sync.WaitGroup
		startRecovery(ctx, context.WithoutCancel(ctx), Config{}, tasks, &log, &wg)
		synctest.Wait()
		synctest.Sleep(2 * time.Minute)
		release <- struct{}{}
		synctest.Sleep(time.Minute - time.Nanosecond)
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
		// Once the ticker is running a slow pass can leave a tick ready.
		// It starts the next pass immediately, unless shutdown won the race.
		synctest.Sleep(2 * time.Minute)
		release <- struct{}{}
		synctest.Wait()
		if got := log.take(); calls.Load() != 3 || !slices.Equal(got, want) {
			t.Errorf("pending tick: calls = %d, events = %v", calls.Load(), got)
		}
		synctest.Sleep(2 * time.Minute)
		cancel()
		close(release)
		wg.Wait()
		if got := log.take(); calls.Load() != 3 || !slices.Equal(got, want[:1]) {
			t.Fatalf("work started after shutdown: calls = %d, events = %v", calls.Load(), got)
		}
	})
}

func TestIsolatedRecoveryKeepsWorkflowsAndOperationsRunning(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var log recoveryLog
		var invites, maintenance atomic.Int32
		recoverInvites := func(context.Context) error {
			invites.Add(1)
			<-release // The host ignores its deadline.
			return nil
		}
		maintain := func(context.Context) error {
			maintenance.Add(1)
			return nil
		}
		cfg := Config{IsolatedRecovery: true, RecoveryTaskTimeout: 20 * time.Second}
		tasks := recoveryTasks(recoverInvites, testWorkflows(t), new(true), maintain)
		var wg sync.WaitGroup
		startRecovery(ctx, context.WithoutCancel(ctx), cfg, tasks, &log, &wg)
		synctest.Wait()
		checkPeers := func(pass int32) {
			t.Helper()
			events := log.take()
			slices.SortFunc(events, func(a, b telemetry.Event) int { return strings.Compare(a.Name, b.Name) })
			want := []telemetry.Event{
				{Kind: "embedded_recovery", Name: "operations", Outcome: "ok"},
				{Kind: "embedded_recovery", Name: "workflows", Outcome: "ok"},
			}
			if invites.Load() != 1 || maintenance.Load() != pass || !slices.Equal(events, want) {
				t.Fatalf("pass %d with blocked invitations: invites = %d, maintenance = %d, events = %v",
					pass, invites.Load(), maintenance.Load(), events)
			}
		}
		checkPeers(1)
		for i := range 2 {
			synctest.Sleep(time.Minute)
			checkPeers(int32(i + 2))
		}
		synctest.Sleep(30 * time.Second)
		unblock()
		synctest.Wait()
		want := telemetry.Event{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: 150 * time.Second}
		if got := log.take(); !slices.Equal(got, []telemetry.Event{want}) {
			t.Fatalf("late return after deadline: events = %v", got)
		}
		synctest.Sleep(time.Minute - time.Nanosecond)
		checkPeers(4)
		synctest.Sleep(time.Nanosecond)
		log.requireOK(t, "invitations")
		cancel()
		wg.Wait()
		synctest.Sleep(time.Minute)
		log.requireOK(t)
		if invites.Load() != 2 || maintenance.Load() != 4 {
			t.Errorf("after shutdown: invites = %d, maintenance = %d", invites.Load(), maintenance.Load())
		}
	})
}

func TestRecoveryTaskTimeoutAndRetry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		isolated bool
	}{{"sequential", false}, {"isolated", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const timeout, interval = 2 * time.Second, 5 * time.Second
				cfg := Config{IsolatedRecovery: tc.isolated, RecoveryTaskTimeout: timeout, RecoveryInterval: interval}
				var log recoveryLog
				var calls atomic.Int32
				host := log.host(func(ctx context.Context) error {
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != timeout || ctx.Err() != nil {
						return errors.New("missing or reused task deadline")
					}
					switch calls.Add(1) {
					case 1:
						<-ctx.Done()
						return ctx.Err()
					case 2:
						return errors.New("temporary failure")
					default:
						return nil
					}
				})
				err := run(t.Context(), cfg, host, func(context.Context) error {
					synctest.Wait()
					synctest.Sleep(timeout - time.Nanosecond)
					log.requireOK(t)
					synctest.Sleep(time.Nanosecond)
					for _, duration := range []time.Duration{timeout, 0} {
						want := telemetry.Event{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: duration}
						if got := log.take(); !slices.Equal(got, []telemetry.Event{want}) {
							t.Fatalf("recovery events = %v, want %v", got, want)
						}
						synctest.Sleep(interval - time.Nanosecond)
						log.requireOK(t)
						synctest.Sleep(time.Nanosecond)
					}
					log.requireOK(t, "invitations")
					return nil
				})
				if err != nil || calls.Load() != 3 {
					t.Errorf("run = %v, calls = %d, want three attempts", err, calls.Load())
				}
			})
		})
	}
}

func TestStartupRecoveryDrainsOnServerStop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		isolated bool
		serveErr error
	}{{false, nil}, {true, errors.New("listener failed")}} {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 3 * time.Second
			var log recoveryLog
			host := log.host(func(ctx context.Context) error {
				if _, ok := ctx.Deadline(); ok {
					t.Error("unexpected task deadline with zero RecoveryTaskTimeout")
				}
				<-ctx.Done()
				return ctx.Err()
			})
			start := time.Now()
			cfg := Config{IsolatedRecovery: tc.isolated, DrainTimeout: timeout}
			err := run(t.Context(), cfg, host, func(context.Context) error {
				synctest.Wait()
				return tc.serveErr
			})
			want := telemetry.Event{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: timeout}
			got := log.take()
			if !errors.Is(err, tc.serveErr) || time.Since(start) != timeout || !slices.Equal(got, []telemetry.Event{want}) {
				t.Fatalf("shutdown after %v: err = %v, events = %v", time.Since(start), err, got)
			}
		})
	}
}

func TestRecoveryDrainsWhileServerStopsAndWaitsForReturn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var log recoveryLog
		var active context.Context
		release, server := make(chan struct{}), make(chan struct{})
		host := log.host(func(taskCtx context.Context) error {
			active = taskCtx
			<-release
			return taskCtx.Err()
		})
		wantErr := errors.New("server stopped")
		result := make(chan error, 1)
		go func() {
			result <- run(ctx, Config{IsolatedRecovery: true}, host, func(context.Context) error {
				<-server
				return wantErr
			})
		}()
		synctest.Wait()
		cancel()
		synctest.Sleep(15*time.Second - time.Nanosecond)
		if active == nil || active.Err() != nil {
			t.Error("expected active task during the default grace period")
		}
		synctest.Sleep(time.Nanosecond)
		if active == nil || !errors.Is(active.Err(), context.Canceled) {
			t.Error("the server was still stopping when the grace period elapsed, but the task was not cancelled")
		}
		close(server)
		synctest.Wait()
		if len(result) != 0 {
			t.Error("runtime returned before the cancelled task finished")
		}
		close(release)
		if err := <-result; !errors.Is(err, wantErr) {
			t.Fatalf("server error = %v, want %v", err, wantErr)
		}
		want := telemetry.Event{Kind: "embedded_recovery", Name: "invitations", Outcome: "error", Duration: 15 * time.Second}
		if got := log.take(); !slices.Equal(got, []telemetry.Event{want}) {
			t.Fatalf("shutdown events = %v, want %v", got, want)
		}
	})
}
