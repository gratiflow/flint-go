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
	moduleID                      = "flint.embedded-background"
	defaultWorkerPollInterval     = 250 * time.Millisecond
	defaultRecoveryInterval       = time.Minute
	defaultDrainTimeout           = 15 * time.Second
	telemetryOutcomeOK            = "ok"
	telemetryOutcomeError         = "error"
	telemetryKindEmbeddedRecovery = "embedded_recovery"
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
	Queues                []QueueWorker
	RecoveryInterval      time.Duration
	InviteRecovery        *bool
	WorkflowRecovery      *bool
	OperationsMaintenance bool
	DrainTimeout          time.Duration
}

// Host resolves panel-owned runtime dependencies when the HTTP server starts.
type Host struct {
	Observer              func(context.Context) telemetry.Observer
	InvitationRecovery    func(context.Context) func(context.Context) error
	OperationsMaintenance func(context.Context) (connection, queueName string, maintain func(context.Context) error, enabled bool)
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
	m := panelweb.Module{
		ID: moduleID,
		Validate: func() error {
			return validate(cloned)
		},
		ServerRuntime: func(ctx context.Context, next func(context.Context) error) error {
			return run(ctx, cloned, host, next)
		},
	}
	panelweb.SetModuleFeature(&m, embeddedOpsFeature{
		maintenance: cloned.OperationsMaintenance,
		queues:      cloned.Queues,
	})
	return m
}

type embeddedOpsFeature struct {
	maintenance bool
	queues      []QueueWorker
}

// Inspection summarizes an embedded background module's configuration for flint:doctor.
type Inspection struct {
	Present               bool
	OperationsMaintenance bool
	Queues                []QueueWorker
}

// Inspect extracts the embedded background configuration from modules, if registered.
func Inspect(modules []panelweb.Module) Inspection {
	for _, m := range modules {
		if f, ok := panelweb.ModuleFeature(m).(embeddedOpsFeature); ok {
			return Inspection{
				Present:               true,
				OperationsMaintenance: f.maintenance,
				Queues:                f.queues,
			}
		}
	}
	return Inspection{}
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

	resolvedWorkers, err := resolveQueueWorkers(ctx, cfg.Queues)
	if err != nil {
		return err
	}
	var maintainOps func(context.Context) error
	if cfg.OperationsMaintenance {
		maintainOps, err = resolveOperationsMaintenance(ctx, host, resolvedWorkers)
		if err != nil {
			return err
		}
	}
	startResolvedQueueWorkers(reserveCtx, drainCtx, resolvedWorkers, obs, &wg)

	runInvites := recoverInvites != nil
	if cfg.InviteRecovery != nil {
		runInvites = *cfg.InviteRecovery && recoverInvites != nil
	}
	wfEngine := safeWorkflowEngine(ctx)
	runWorkflows := wfEngine != nil && hasDatabaseWorkflowStore(wfEngine)
	if cfg.WorkflowRecovery != nil {
		runWorkflows = *cfg.WorkflowRecovery && wfEngine != nil
	}
	if runInvites || runWorkflows || maintainOps != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runRecoveryLoop(
				reserveCtx, drainCtx, recoveryInterval,
				recoveryTasks{
					invites:    recoverInvites,
					runInvites: runInvites,
					workflows:  wfEngine,
					runWF:      runWorkflows,
					maintainOp: maintainOps,
				},
				obs,
			)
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

type resolvedQueueWorker struct {
	worker      *queue.Worker
	connection  string
	queues      []string
	concurrency int
	poll        time.Duration
}

type recoveryTasks struct {
	invites    func(context.Context) error
	runInvites bool
	workflows  *workflow.Workflows
	runWF      bool
	maintainOp func(context.Context) error
}

func resolveQueueWorkers(ctx context.Context, specs []QueueWorker) ([]resolvedQueueWorker, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	native := queue.From(ctx)
	resolved := make([]resolvedQueueWorker, 0, len(specs))
	for _, spec := range specs {
		conn := strings.TrimSpace(spec.Connection)
		if conn == "" {
			conn = native.DefaultConnection()
		}
		queues := make([]string, len(spec.Queues))
		for i, name := range spec.Queues {
			queues[i] = strings.TrimSpace(name)
		}
		if len(queues) == 0 {
			if def, ok := native.QueueOf(conn); ok && def != "" {
				queues = []string{def}
			} else {
				queues = []string{"default"}
			}
		}
		worker, err := native.Worker(conn)
		if err != nil {
			return nil, fmt.Errorf("flint: embedded background worker %q: %w", conn, err)
		}
		concurrency := max(spec.Concurrency, 1)
		poll := spec.PollInterval
		if poll == 0 {
			poll = defaultWorkerPollInterval
		}
		resolved = append(resolved, resolvedQueueWorker{
			worker:      worker,
			connection:  conn,
			queues:      queues,
			concurrency: concurrency,
			poll:        poll,
		})
	}
	return resolved, nil
}

func resolveOperationsMaintenance(
	ctx context.Context, host Host, workers []resolvedQueueWorker,
) (func(context.Context) error, error) {
	if host.OperationsMaintenance == nil {
		return nil, errors.New("flint: embedded background OperationsMaintenance requires operations.Module")
	}
	opsConn, opsQueue, maintain, enabled := host.OperationsMaintenance(ctx)
	if !enabled || maintain == nil {
		return nil, errors.New("flint: embedded background OperationsMaintenance requires operations.Module")
	}
	if !workersCoverQueue(workers, opsConn, opsQueue) {
		return nil, fmt.Errorf(
			"flint: embedded background OperationsMaintenance requires a queue worker polling connection %q queue %q",
			opsConn, opsQueue,
		)
	}
	return maintain, nil
}

func workersCoverQueue(workers []resolvedQueueWorker, conn, queueName string) bool {
	for _, w := range workers {
		if w.connection == conn && slices.Contains(w.queues, queueName) {
			return true
		}
	}
	return false
}

func startResolvedQueueWorkers(
	reserveCtx, drainCtx context.Context,
	workers []resolvedQueueWorker,
	obs telemetry.Observer,
	wg *sync.WaitGroup,
) {
	for _, rw := range workers {
		for range rw.concurrency {
			wg.Add(1)
			go func(item resolvedQueueWorker) {
				defer wg.Done()
				runWorkerLoop(reserveCtx, drainCtx, item.worker, item.connection, item.queues, item.poll, obs)
			}(rw)
		}
	}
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
			obs.Observe(reserveCtx, telemetry.Event{Kind: "embedded_worker_reserve", Name: connName, Outcome: telemetryOutcomeError})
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
	tasks recoveryTasks,
	obs telemetry.Observer,
) {
	runOperationsMaintenance := func() {
		if tasks.maintainOp == nil {
			return
		}
		start := time.Now()
		err := tasks.maintainOp(drainCtx)
		outcome := telemetryOutcomeOK
		if err != nil {
			outcome = telemetryOutcomeError
			slog.WarnContext(drainCtx, "Flint embedded operations maintenance failed", "error", err)
		}
		obs.Observe(drainCtx, telemetry.Event{
			Kind:     telemetryKindEmbeddedRecovery,
			Name:     "operations",
			Outcome:  outcome,
			Duration: time.Since(start),
		})
	}
	if tasks.maintainOp != nil && reserveCtx.Err() == nil {
		runOperationsMaintenance()
	}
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
			if tasks.runInvites && tasks.invites != nil {
				start := time.Now()
				err := tasks.invites(drainCtx)
				outcome := telemetryOutcomeOK
				if err != nil {
					outcome = telemetryOutcomeError
					slog.WarnContext(drainCtx, "Flint embedded invitation recovery failed", "error", err)
				}
				obs.Observe(drainCtx, telemetry.Event{
					Kind:     telemetryKindEmbeddedRecovery,
					Name:     "invitations",
					Outcome:  outcome,
					Duration: time.Since(start),
				})
			}
			if tasks.runWF && tasks.workflows != nil {
				start := time.Now()
				_, err := tasks.workflows.Recover(drainCtx)
				outcome := telemetryOutcomeOK
				if err != nil {
					outcome = telemetryOutcomeError
					slog.WarnContext(drainCtx, "Flint embedded workflow recovery failed", "error", err)
				}
				obs.Observe(drainCtx, telemetry.Event{
					Kind:     telemetryKindEmbeddedRecovery,
					Name:     "workflows",
					Outcome:  outcome,
					Duration: time.Since(start),
				})
			}
			runOperationsMaintenance()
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
