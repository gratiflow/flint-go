package embeddedbg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/telemetry"
)

const (
	moduleID                  = "flint.embedded-background"
	defaultWorkerPollInterval = 250 * time.Millisecond
	defaultRecoveryInterval   = time.Minute
	defaultDrainTimeout       = 15 * time.Second
	telemetryOutcomeOK        = "ok"
	telemetryOutcomeError     = "error"
)

// QueueWorker configures one in-process Laravel queue worker group.
type QueueWorker struct {
	Connection   string
	Queues       []string
	Concurrency  int
	PollInterval time.Duration
}

// Config configures opt-in single-binary background workers and recovery ticks.
type Config struct {
	Queues           []QueueWorker
	RecoveryInterval time.Duration
	InviteRecovery   *bool
	WorkflowRecovery *bool
	DrainTimeout     time.Duration
}

// Host resolves panel-owned runtime dependencies when the HTTP server starts.
type Host struct {
	Observer           func(context.Context) telemetry.Observer
	InvitationRecovery func(context.Context) func(context.Context) error
}

// Module builds the opt-in embedded background worker module.
func Module(cfg Config, host Host) panelweb.Module {
	cloned := cfg
	cloned.Queues = make([]QueueWorker, len(cfg.Queues))
	for i, w := range cfg.Queues {
		w.Queues = slices.Clone(w.Queues)
		cloned.Queues[i] = w
	}
	if cfg.InviteRecovery != nil {
		v := *cfg.InviteRecovery
		cloned.InviteRecovery = &v
	}
	if cfg.WorkflowRecovery != nil {
		v := *cfg.WorkflowRecovery
		cloned.WorkflowRecovery = &v
	}
	return panelweb.Module{
		ID: moduleID,
		Validate: func() error {
			return validate(cloned)
		},
		ServerRuntime: func(ctx context.Context, next func(context.Context) error) error {
			return run(ctx, cloned, host, next)
		},
	}
}

func validate(cfg Config) error {
	if cfg.RecoveryInterval < 0 {
		return errors.New("flint: embedded background recovery interval must not be negative")
	}
	if cfg.DrainTimeout < 0 {
		return errors.New("flint: embedded background drain timeout must not be negative")
	}
	for i, w := range cfg.Queues {
		if w.Concurrency < 0 {
			return fmt.Errorf("flint: embedded background worker %d concurrency must not be negative", i)
		}
		if w.PollInterval < 0 {
			return fmt.Errorf("flint: embedded background worker %d poll interval must not be negative", i)
		}
		for _, name := range w.Queues {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("flint: embedded background worker %d contains an empty queue name", i)
			}
		}
	}
	return nil
}

func run(ctx context.Context, cfg Config, host Host, next func(context.Context) error) error {
	var obs telemetry.Observer = telemetry.NoopObserver{}
	if host.Observer != nil {
		obs = telemetry.NormalizeObserver(host.Observer(ctx))
	}
	var recoverInvites func(context.Context) error
	if host.InvitationRecovery != nil {
		recoverInvites = host.InvitationRecovery(ctx)
	}
	recoveryInterval := cfg.RecoveryInterval
	if recoveryInterval == 0 {
		recoveryInterval = defaultRecoveryInterval
	}
	drainTimeout := cfg.DrainTimeout
	if drainTimeout == 0 {
		drainTimeout = defaultDrainTimeout
	}

	reserveCtx, stopReserve := context.WithCancel(ctx)
	defer stopReserve()
	drainCtx, cancelDrain := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelDrain()

	var wg sync.WaitGroup

	if err := startQueueWorkers(ctx, reserveCtx, drainCtx, cfg.Queues, obs, &wg); err != nil {
		return err
	}

	runInvites := recoverInvites != nil
	if cfg.InviteRecovery != nil {
		runInvites = *cfg.InviteRecovery && recoverInvites != nil
	}
	wfEngine := safeWorkflowEngine(ctx)
	runWorkflows := wfEngine != nil && hasDatabaseWorkflowStore(wfEngine)
	if cfg.WorkflowRecovery != nil {
		runWorkflows = *cfg.WorkflowRecovery && wfEngine != nil
	}
	if runInvites || runWorkflows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runRecoveryLoop(reserveCtx, drainCtx, recoveryInterval, runInvites, recoverInvites, runWorkflows, wfEngine, obs)
		}()
	}

	serveErr := next(ctx)

	stopReserve()
	timer := time.AfterFunc(drainTimeout, cancelDrain)
	wg.Wait()
	timer.Stop()
	cancelDrain()
	return serveErr
}

func startQueueWorkers(
	ctx, reserveCtx, drainCtx context.Context,
	specs []QueueWorker,
	obs telemetry.Observer,
	wg *sync.WaitGroup,
) error {
	if len(specs) == 0 {
		return nil
	}
	native := queue.From(ctx)
	for _, spec := range specs {
		conn := strings.TrimSpace(spec.Connection)
		if conn == "" {
			conn = native.DefaultConnection()
		}
		queues := slices.Clone(spec.Queues)
		if len(queues) == 0 {
			if def, ok := native.QueueOf(conn); ok && def != "" {
				queues = []string{def}
			} else {
				queues = []string{"default"}
			}
		}
		worker, err := native.Worker(conn)
		if err != nil {
			return fmt.Errorf("flint: embedded background worker %q: %w", conn, err)
		}
		concurrency := max(spec.Concurrency, 1)
		poll := spec.PollInterval
		if poll == 0 {
			poll = defaultWorkerPollInterval
		}
		for range concurrency {
			wg.Add(1)
			go func(w *queue.Worker, connName string, qNames []string, interval time.Duration) {
				defer wg.Done()
				runWorkerLoop(reserveCtx, drainCtx, w, connName, qNames, interval, obs)
			}(worker, conn, queues, poll)
		}
	}
	return nil
}

func runWorkerLoop(
	reserveCtx, drainCtx context.Context,
	worker *queue.Worker,
	connName string,
	queues []string,
	poll time.Duration,
	obs telemetry.Observer,
) {
	for reserveCtx.Err() == nil {
		job, err := worker.Reserve(reserveCtx, queues)
		if err != nil {
			if reserveCtx.Err() != nil {
				return
			}
			slog.WarnContext(reserveCtx, "Flint embedded queue worker reserve failed", "connection", connName, "error", err)
			obs.Observe(reserveCtx, telemetry.Event{Kind: "embedded_worker", Name: connName, Outcome: telemetryOutcomeError})
			if !waitPoll(reserveCtx, poll) {
				return
			}
			continue
		}
		if job == nil {
			if !waitPoll(reserveCtx, poll) {
				return
			}
			continue
		}
		start := time.Now()
		processed, procErr := worker.Process(drainCtx, job)
		outcome := telemetryOutcomeOK
		if procErr != nil || processed.Err != nil {
			outcome = telemetryOutcomeError
		}
		obs.Observe(drainCtx, telemetry.Event{
			Kind:     "embedded_worker",
			Name:     connName,
			Outcome:  outcome,
			Duration: time.Since(start),
		})
	}
}

func runRecoveryLoop(
	reserveCtx, drainCtx context.Context,
	interval time.Duration,
	runInvites bool,
	recoverInvites func(context.Context) error,
	runWorkflows bool,
	wfEngine *workflow.Workflows,
	obs telemetry.Observer,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-reserveCtx.Done():
			return
		case <-ticker.C:
			if reserveCtx.Err() != nil {
				return
			}
			if runInvites && recoverInvites != nil {
				start := time.Now()
				err := recoverInvites(drainCtx)
				outcome := telemetryOutcomeOK
				if err != nil {
					outcome = telemetryOutcomeError
					slog.WarnContext(drainCtx, "Flint embedded invitation recovery failed", "error", err)
				}
				obs.Observe(drainCtx, telemetry.Event{
					Kind:     "embedded_recovery",
					Name:     "invitations",
					Outcome:  outcome,
					Duration: time.Since(start),
				})
			}
			if runWorkflows && wfEngine != nil {
				start := time.Now()
				_, err := wfEngine.Recover(drainCtx)
				outcome := telemetryOutcomeOK
				if err != nil {
					outcome = telemetryOutcomeError
					slog.WarnContext(drainCtx, "Flint embedded workflow recovery failed", "error", err)
				}
				obs.Observe(drainCtx, telemetry.Event{
					Kind:     "embedded_recovery",
					Name:     "workflows",
					Outcome:  outcome,
					Duration: time.Since(start),
				})
			}
		}
	}
}

func waitPoll(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func safeWorkflowEngine(ctx context.Context) (engine *workflow.Workflows) {
	defer func() { _ = recover() }()
	return workflow.From(ctx)
}

func hasDatabaseWorkflowStore(engine *workflow.Workflows) bool {
	if engine == nil {
		return false
	}
	_, ok := engine.Store().(*workflow.DatabaseStore)
	return ok
}
