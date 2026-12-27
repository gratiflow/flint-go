package flint

import (
	"context"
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
	// OperationsMaintenance explicitly enables periodic operations maintenance
	// ticks (recovery of interrupted operations, expiration, file/receipt cleanup,
	// acknowledgement retries, and notice dispatch) inside the HTTP process.
	// When true, operations.Module must be enabled and Queues must include a worker
	// polling the operations connection and queue.
	OperationsMaintenance bool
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
