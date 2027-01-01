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
	IsolatedRecovery      bool
	RecoveryTaskTimeout   time.Duration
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
	if cfg.RecoveryTaskTimeout < 0 {
		return errors.New("flint: embedded background recovery task timeout must not be negative")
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
	if ctx.Err() != nil {
		return next(ctx)
	}
	var recoverInvites func(context.Context) error
	if host.InvitationRecovery != nil && (cfg.InviteRecovery == nil || *cfg.InviteRecovery) {
		recoverInvites = host.InvitationRecovery(ctx)
	}
	tasks := recoveryTasks(recoverInvites, safeWorkflowEngine(ctx), cfg.WorkflowRecovery, maintainOps)
	if len(resolvedWorkers) == 0 && len(tasks) == 0 {
		return next(ctx)
	}
	var obs telemetry.Observer = telemetry.NoopObserver{}
	if host.Observer != nil {
		obs = telemetry.NormalizeObserver(host.Observer(ctx))
	}
	reserveCtx, stopReserve := context.WithCancel(ctx)
	defer stopReserve()
	drainCtx, cancelDrain := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelDrain()

	var wg sync.WaitGroup
	startResolvedQueueWorkers(reserveCtx, drainCtx, resolvedWorkers, obs, &wg)
	startRecovery(reserveCtx, drainCtx, cfg, tasks, obs, &wg)

	// Either the parent can stop first or the server can return on its own.
	// Give active jobs one shared grace period, even if next is still draining.
	drainTimeout := cfg.DrainTimeout
	if drainTimeout == 0 {
		drainTimeout = defaultDrainTimeout
	}
	startDrain := sync.OnceValue(func() *time.Timer { return time.AfterFunc(drainTimeout, cancelDrain) })
	stopWatch := context.AfterFunc(reserveCtx, func() { startDrain() })
	serveErr := next(ctx)
	stopWatch()
	stopReserve()
	timer := startDrain()
	wg.Wait()
	timer.Stop()
	return serveErr
}

type resolvedQueueWorker struct {
	worker      *queue.Worker
	connection  string
	queues      []string
	concurrency int
	poll        time.Duration
}

type recoveryTask struct {
	name, warning string
	run           func(context.Context) error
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

func recoveryTasks(
	invites func(context.Context) error,
	workflows *workflow.Workflows,
	workflowRecovery *bool,
	maintain func(context.Context) error,
) []recoveryTask {
	tasks := make([]recoveryTask, 0, 3)
	if invites != nil {
		tasks = append(tasks, recoveryTask{"invitations", "Flint embedded invitation recovery failed", invites})
	}
	runWorkflows := hasDatabaseWorkflowStore(workflows)
	if workflowRecovery != nil {
		runWorkflows = *workflowRecovery
	}
	if runWorkflows && workflows != nil {
		tasks = append(tasks, recoveryTask{"workflows", "Flint embedded workflow recovery failed", func(ctx context.Context) error {
			_, err := workflows.Recover(ctx)
			return err
		}})
	}
	if maintain != nil {
		tasks = append(tasks, recoveryTask{"operations", "Flint embedded operations maintenance failed", maintain})
	}
	return tasks
}

func startRecovery(
	reserveCtx, drainCtx context.Context,
	cfg Config, tasks []recoveryTask, obs telemetry.Observer, wg *sync.WaitGroup,
) {
	if len(tasks) == 0 {
		return
	}
	interval := cfg.RecoveryInterval
	if interval == 0 {
		interval = defaultRecoveryInterval
	}
	if cfg.IsolatedRecovery {
		for _, task := range tasks {
			wg.Go(func() {
				for reserveCtx.Err() == nil {
					task.execute(drainCtx, cfg.RecoveryTaskTimeout, obs)
					if !waitPoll(reserveCtx, interval) {
						return
					}
				}
			})
		}
		return
	}

	// Preserve the original cadence: start a single ticker after the first pass.
	wg.Go(func() {
		runCycle := func() {
			for _, task := range tasks {
				if reserveCtx.Err() != nil {
					return
				}
				task.execute(drainCtx, cfg.RecoveryTaskTimeout, obs)
			}
		}
		runCycle()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-reserveCtx.Done():
				return
			case <-ticker.C:
				runCycle()
			}
		}
	})
}

func (task recoveryTask) execute(drainCtx context.Context, timeout time.Duration, obs telemetry.Observer) {
	start := time.Now()
	ctx := drainCtx
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(drainCtx, timeout)
		defer cancel()
	}
	err := task.run(ctx)
	if err == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = ctx.Err()
	}
	outcome := telemetryOutcomeOK
	if err != nil {
		outcome = telemetryOutcomeError
		slog.WarnContext(drainCtx, task.warning, "error", err)
	}
	obs.Observe(drainCtx, telemetry.Event{
		Kind:     telemetryKindEmbeddedRecovery,
		Name:     task.name,
		Outcome:  outcome,
		Duration: time.Since(start),
	})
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
