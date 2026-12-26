package flint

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

	"github.com/gratiflow/flint-go/internal/accesscheck"
	opsmod "github.com/gratiflow/flint-go/internal/modules/operations"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/telemetry"
)

const (
	embeddedBackgroundModuleID = "flint.embedded-background"
	defaultWorkerPollInterval  = 250 * time.Millisecond
	defaultRecoveryInterval    = time.Minute
	defaultDrainTimeout        = 15 * time.Second
	telemetryOutcomeOK         = "ok"
	telemetryOutcomeError      = "error"
)

// EmbeddedQueueWorker configures one in-process Laravel queue worker group
// managed by [WithEmbeddedBackground] during HTTP server execution.
type EmbeddedQueueWorker struct {
	// Connection selects the Laravel queue connection. Empty uses the default connection.
	Connection string
	// Queues lists queues to poll in priority order. Empty uses the connection's default queue.
	Queues []string
	// Concurrency is the number of concurrent worker goroutines. Zero defaults to 1.
	Concurrency int
	// PollInterval is the idle pause between empty reserve checks. Zero defaults to 250ms.
	PollInterval time.Duration
}

// EmbeddedBackgroundConfig configures opt-in single-binary background workers
// and periodic invitation/workflow recovery ticks inside the HTTP server process.
type EmbeddedBackgroundConfig struct {
	// Queues configures optional in-process Laravel queue workers.
	Queues []EmbeddedQueueWorker
	// RecoveryInterval controls how often invitation and workflow recovery ticks run.
	// Zero defaults to 1 minute.
	RecoveryInterval time.Duration
	// InviteRecovery enables periodic invitation workflow recovery.
	// Nil defaults to true whenever administrator invitations are enabled on the panel.
	InviteRecovery *bool
	// WorkflowRecovery enables periodic native workflow.Recover ticks.
	// Nil defaults to true whenever a Laravel database workflow store is configured.
	WorkflowRecovery *bool
	// DrainTimeout bounds how long in-flight embedded jobs and recovery ticks may
	// finish after the HTTP server begins shutting down, before app.Close runs.
	// Zero defaults to 15 seconds.
	DrainTimeout time.Duration
}

// WithEmbeddedBackground installs an opt-in module that runs configured Laravel
// queue workers and periodic recovery ticks inside the HTTP server process
// (laravel.HostServer via RunServerRuntime). Ordinary CLI commands (such as
// migrate or flint:doctor) never start these workers.
func WithEmbeddedBackground(cfg EmbeddedBackgroundConfig) Module {
	cloned := cfg
	cloned.Queues = make([]EmbeddedQueueWorker, len(cfg.Queues))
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
	return Module{
		ID: embeddedBackgroundModuleID,
		Validate: func() error {
			return validateEmbeddedBackground(cloned)
		},
		ServerRuntime: func(ctx context.Context, next func(context.Context) error) error {
			return runEmbeddedBackground(ctx, cloned, next)
		},
	}
}

func validateEmbeddedBackground(cfg EmbeddedBackgroundConfig) error {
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

func runEmbeddedBackground(ctx context.Context, cfg EmbeddedBackgroundConfig, next func(context.Context) error) error {
	p, _ := PanelFromContext(ctx)
	var obs telemetry.Observer = telemetry.NoopObserver{}
	var inv *invitationPanel
	if p != nil {
		obs = telemetry.NormalizeObserver(p.config.Observer)
		if ops := p.operations.Load(); ops != nil {
			inv = ops.invitation
		}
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

	if err := startEmbeddedQueueWorkers(ctx, reserveCtx, drainCtx, cfg.Queues, obs, &wg); err != nil {
		return err
	}

	// Start periodic recovery loop if either invitation or workflow recovery is enabled.
	runInvites := inv != nil
	if cfg.InviteRecovery != nil {
		runInvites = *cfg.InviteRecovery && inv != nil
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
			runEmbeddedRecoveryLoop(reserveCtx, drainCtx, recoveryInterval, runInvites, inv, runWorkflows, wfEngine, obs)
		}()
	}

	serveErr := next(ctx)

	// Stop reserving new jobs immediately, then allow in-flight work up to DrainTimeout
	// to finish cleanly before RunServerRuntime returns and app.Close() closes DB pools.
	stopReserve()
	timer := time.AfterFunc(drainTimeout, cancelDrain)
	wg.Wait()
	timer.Stop()
	cancelDrain()
	return serveErr
}

func startEmbeddedQueueWorkers(
	ctx, reserveCtx, drainCtx context.Context,
	specs []EmbeddedQueueWorker,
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
				runEmbeddedWorkerLoop(reserveCtx, drainCtx, w, connName, qNames, interval, obs)
			}(worker, conn, queues, poll)
		}
	}
	return nil
}

func runEmbeddedWorkerLoop(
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

func runEmbeddedRecoveryLoop(
	reserveCtx, drainCtx context.Context,
	interval time.Duration,
	runInvites bool,
	inv *invitationPanel,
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
			if runInvites && inv != nil {
				start := time.Now()
				err := inv.Recover(drainCtx)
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

func compileBackgroundBefore(ctx *compileContext) error {
	p, ops := ctx.panel, ctx.operations
	host := opsmod.Host{
		MCPBatch: func(ctx context.Context, id, proposal, key string, start, end, total int) error {
			if ops.mcp == nil {
				return ErrOperationUnavailable
			}
			return ops.mcp.RunBatch(ctx, id, proposal, key, start, end, total)
		},
		CheckApp:       p.checkRegistration(ops),
		Prefix:         func() string { return ops.prefix },
		URL:            p.URL,
		HasAuthPolicy:  p.transportIndependentAuth,
		AuthorizeActor: p.authorizeOperationActor,
		WithJournal:    p.withJournal,
	}
	if n := p.config.notifications; n != nil {
		host.HasNotificationKind = n.HasKind
		host.ResolveNotification = p.Inbox().ResolvePreference
	}
	m, service, err := opsmod.Bind(ctx.module, host, ops.resources)
	if err != nil {
		return err
	}
	ctx.modules[ctx.index], ops.background = m, service
	return nil
}

func (p *Panel) authorizeOperationActor(ctx context.Context, actor Principal) (context.Context, error) {
	if err := p.directHostPolicy(ctx, actor); err != nil {
		return nil, err
	}
	if p.config.independentAuth {
		if actor.Namespace != panel.AdminNamespace {
			return nil, resource.ErrForbidden
		}
		if err := p.verifyUploadActor(ctx); err != nil {
			return nil, err
		}
	}
	ctx = p.withJournal(ctx, actor, false)
	if p.config.access == nil {
		return ctx, nil
	}
	decision, err := p.operationDecision(ctx, actor)
	if err != nil {
		return nil, err
	}
	ctx = accesscheck.Bind(ctx, decision)
	return context.WithValue(ctx, operationAccessKey{}, p), nil
}

func (p *Panel) backgroundService() *opsmod.Service {
	ops := p.operations.Load()
	if ops != nil && ops.background != nil {
		return ops.background
	}
	return opsmod.Unavailable(p.checkRegistration(ops))
}

// Operations returns the background operation center methods for this panel.
func (p *Panel) Operations() operations.Service {
	return opsmod.NewFacadeService(p.backgroundService)
}
