package flint

import (
	"context"
	"errors"
	"time"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/embeddedbg"
	opsmod "github.com/gratiflow/flint-go/internal/modules/operations"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/telemetry"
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

// EmbeddedBackgroundConfig configures queue workers, recovery and operations
// maintenance inside the HTTP server process.
type EmbeddedBackgroundConfig struct {
	// Queues configures optional in-process Laravel queue workers.
	Queues []EmbeddedQueueWorker
	// RecoveryInterval sets the ticker period after the initial sequential pass.
	// With IsolatedRecovery, each task waits this long after it returns.
	// Zero defaults to one minute.
	RecoveryInterval time.Duration
	// InviteRecovery enables administrator invitation recovery at startup and on each tick.
	// Nil defaults to true whenever administrator invitations are enabled on the panel.
	InviteRecovery *bool
	// WorkflowRecovery enables Laravel workflow recovery at startup and on each tick.
	// Nil defaults to true whenever a Laravel database workflow store is configured.
	WorkflowRecovery *bool
	// OperationsMaintenance enables operations maintenance at startup and on
	// each tick (recovery of interrupted operations, expiration, file/receipt
	// cleanup, acknowledgement retries, and notice dispatch).
	// When true, operations.Module must be enabled and Queues must include a worker
	// polling the operations connection and queue.
	OperationsMaintenance bool
	// DrainTimeout gives in-flight jobs and recovery tasks time to finish on
	// shutdown before Flint cancels their context and waits for them to return.
	// Zero defaults to 15 seconds.
	DrainTimeout time.Duration
	// IsolatedRecovery runs each enabled recovery or maintenance task in its
	// own loop. A slow task never overlaps itself or holds up the other loops.
	// The default is one sequential loop.
	IsolatedRecovery bool
	// RecoveryTaskTimeout gives each recovery or maintenance invocation its
	// own context deadline in either mode. Zero adds no deadline. Cancellation
	// is cooperative. Flint waits for the task to return before running it
	// again or closing the application. Queue jobs keep their own timeouts.
	RecoveryTaskTimeout time.Duration
}

// WithEmbeddedBackground runs Laravel queue workers and recovery only during
// HTTP serving via [Panel.Run] or [Panel.RunServerRuntime]. Ordinary CLI
// commands such as migrate and flint:doctor do not start them.
//
// By default one goroutine immediately runs administrator invitation recovery,
// Laravel workflow recovery, then operations maintenance. It skips disabled
// tasks and repeats the sequence on each RecoveryInterval tick.
// Passes in this goroutine never overlap. With IsolatedRecovery the enabled
// tasks start independently. HTTP serving and queue workers do not wait for
// the first pass to finish in either mode.
//
// If the host needs a database lock before workers or recovery start, register
// a readiness [Module] and append its ID to the returned module's Requires.
// In the readiness module's ServerRuntime, acquire the lock before calling
// next(ctx) and hold it until next returns, including during shutdown.
func WithEmbeddedBackground(cfg EmbeddedBackgroundConfig) Module {
	workers := make([]embeddedbg.QueueWorker, len(cfg.Queues))
	for i, w := range cfg.Queues {
		workers[i] = embeddedbg.QueueWorker{
			Connection:   w.Connection,
			Queues:       w.Queues,
			Concurrency:  w.Concurrency,
			PollInterval: w.PollInterval,
		}
	}
	return embeddedbg.Module(embeddedbg.Config{
		Queues:                workers,
		RecoveryInterval:      cfg.RecoveryInterval,
		InviteRecovery:        cfg.InviteRecovery,
		WorkflowRecovery:      cfg.WorkflowRecovery,
		OperationsMaintenance: cfg.OperationsMaintenance,
		DrainTimeout:          cfg.DrainTimeout,
		IsolatedRecovery:      cfg.IsolatedRecovery,
		RecoveryTaskTimeout:   cfg.RecoveryTaskTimeout,
	}, embeddedbg.Host{
		Observer: func(ctx context.Context) telemetry.Observer {
			if p, ok := PanelFromContext(ctx); ok && p != nil {
				return p.config.Observer
			}
			return nil
		},
		InvitationRecovery: func(ctx context.Context) func(context.Context) error {
			if p, ok := PanelFromContext(ctx); ok && p != nil {
				if ops := p.operations.Load(); ops != nil && ops.invitation != nil {
					return ops.invitation.Recover
				}
			}
			return nil
		},
		OperationsMaintenance: func(ctx context.Context) (string, string, func(context.Context) error, bool) {
			if p, ok := PanelFromContext(ctx); ok && p != nil {
				if ops := p.operations.Load(); ops != nil && ops.background != nil {
					conn, q := ops.background.ResolvedQueue()
					return conn, q, ops.background.Maintain, true
				}
			}
			return "", "", nil, false
		},
	})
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

func compileBackgroundAfter(ctx *compileContext) error {
	if !ctx.bundle.DevHMR && !ctx.bundle.ExternalOperations && ctx.operations.background.HasExternalSources() {
		return errors.New("flint: operations.Config.ExternalSources requires externalOperations capability in the selected client. " +
			"Rebuild the client with the bundled SDK")
	}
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
