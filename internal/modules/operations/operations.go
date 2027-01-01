package operations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/notification"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go/internal/exporting"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/notifprefs"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// Config uses a durable Laravel queue and a private disk shared by web and workers.
// Retention defaults to 24 hours. Import receipts keep their own 24-hour lifetime.
type Config struct {
	Connection, Queue, Disk string
	Retention               time.Duration
	// Scope is required when the application selects a partition outside the principal.
	Scope OperationScope
	// Notify builds one native payload for the currently selected verified channel.
	Notify func(context.Context, OperationNotice) (notification.Messages, error)
	// ExternalSources adds personal host jobs to the web center only. List, Read,
	// notifications, files and the queue worker continue to use native operations.
	ExternalSources []ExternalSource
}

// OperationScope recovers trusted host context, never a browser-specified tenant.
// Current must identify the active partition. Restore must verify membership anew.
type OperationScope = panel.OperationScope

const (
	OperationQueued  = "queued"
	OperationRunning = "running"
	OperationReady   = "ready"
	OperationFailed  = "failed"
	OperationExpired = "expired"

	ModuleID       = "flint.operations"
	operationsPath = "/operations"
	operationsPage = "Flint/Operations"
	exportKind     = "export"
	previewKind    = "import.preview"
	applyKind      = "import.apply"
)

var (
	ErrOperationConflict = errors.New("flint: operation already submitted with different input")
	ErrOperationExpired  = errors.New("flint: operation result expired")
	ErrOperationPending  = errors.New("flint: result is not ready")
	ErrExportStale       = errors.New("flint: export changed, request a new export")
)

// Operation never exposes the file key, source, filters, row IDs or credentials.
type Operation struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Resource   string     `json:"resource"`
	Format     string     `json:"format"`
	Status     string     `json:"status"`
	Code       string     `json:"code,omitempty"`
	Attempt    int        `json:"attempt"`
	Processed  int        `json:"processed"`
	Total      *int       `json:"total,omitempty"`
	Rows       int        `json:"rows"`
	Skipped    int        `json:"skipped"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	Unread     bool       `json:"unread"`
	Superseded bool       `json:"superseded,omitempty"`
}

// OperationQuery selects a bounded page, newest first.
type OperationQuery struct {
	After string
	Limit int
}

// OperationPage includes owner-wide counts independent of pagination.
type OperationPage struct {
	Items          []Operation
	Next           string
	Unread, Active int
}

// QueueExportRequest identifies a single command across transport retries.
type QueueExportRequest struct {
	IdempotencyKey string
	Request        exporting.Request
}

// ExportDownload releases the stream on Close, keeping the stored file for later downloads.
type ExportDownload struct {
	io.ReadCloser
	Name, ContentType string
	Size              int64
}

// Module installs an optional personal operation centre.
func Module(cfg Config) panelweb.Module {
	cfg.ExternalSources = slices.Clone(cfg.ExternalSources)
	if cfg.Retention == 0 {
		cfg.Retention = 24 * time.Hour
	}
	if cfg.Disk == "" {
		cfg.Disk = "local"
	}
	module := panelweb.Module{
		ID: ModuleID, Pages: []string{operationsPage}, Package: Package{cfg: cfg},
		Migrations: []db.Migration{
			operationMigration(), notificationOutboxMigration(), operationDismissMigration(), operationExecutionMigration(),
		},
	}
	panelweb.SetRequiredTables(&module, map[string][]string{
		operationsTable: {
			"id", opOwner, opCommand, opDigest, opKind, opFormat, opStatus, "resource", opSuccessor, opCode, opPayload,
			opAttempt, opProcessed, opRowsCount, opSkipped, opUnread, opExpiry, opPurge, opTotal, "created_at", opNext, opDismissed,
			opExecRef, opExecStore, opExecBinding, opExecVersion, opExecWrites, opExecDeadline, opExecAck,
		},
		objectsTable: {"id", "disk", "backend", opExpiry, opNext},
		noticeTable:  {"id", noticeLease, opAttempt, opNext, noticeDispatch},
	})
	return module
}

type Host struct {
	MCPBatch            func(ctx context.Context, id, proposal, key string, start, end, total int) error
	CheckApp            func(context.Context) bool
	Prefix              func() string
	URL                 func(string) string
	HasAuthPolicy       func() bool
	AuthorizeActor      func(context.Context, panel.Principal) (context.Context, error)
	WithJournal         func(context.Context, panel.Principal, bool) context.Context
	HasNotificationKind func(string) bool
	ResolveNotification func(context.Context, string) (notifprefs.Delivery, error)
}

type Service struct {
	widgets            map[string]operationWidget
	unavailable        bool
	cfg                Config
	resolvedConnection string
	resolvedQueue      string
	host               Host
	resources          map[string]laravelmodel.Compiled
}

// ResolvedQueue returns the effective Laravel queue connection and queue name
// used for background operation jobs and maintenance ticks.
func (p *Service) ResolvedQueue() (connection, queueName string) {
	if p == nil {
		return "", ""
	}
	conn := p.resolvedConnection
	if conn == "" {
		conn = p.cfg.Connection
	}
	q := p.resolvedQueue
	if q == "" {
		q = p.cfg.Queue
	}
	return conn, q
}

// Maintain executes one idempotent maintenance pass (recovery, expiration,
// object cleanup, receipt pruning, acknowledgement retries, and notice dispatch).
func (p *Service) Maintain(ctx context.Context) error {
	if p == nil || !p.host.CheckApp(ctx) {
		return panel.ErrPanelNotRegistered
	}
	if p.unavailable {
		return panel.ErrOperationUnavailable
	}
	return p.maintainOperations(p.backgroundContext(ctx))
}

// Unavailable preserves the original validation order. An invalid import
// command fails before the caller's panel or module registration is checked.
func Unavailable(checkApp func(context.Context) bool) *Service {
	return &Service{unavailable: true, host: Host{CheckApp: checkApp}}
}

func (p *Service) Scope() panel.OperationScope { return p.cfg.Scope }

// HasExternalSources reports whether the web center also displays host jobs.
func (p *Service) HasExternalSources() bool { return len(p.cfg.ExternalSources) > 0 }

type Package struct {
	cfg     Config
	service *Service
}

func validateOperationDisk(cfg *config.Config, name string) error {
	var public bool
	switch disk := cfg.Filesystems.Disks[name].(type) {
	case config.LocalDisk:
		public = disk.Public
	case config.CloudDisk:
		public = disk.URL != ""
	case config.S3Disk:
		// The host also has to enforce the bucket access policy.
		public = disk.URL != ""
	default:
		return fmt.Errorf("flint: unsupported operations disk %q", name)
	}
	if public {
		return errors.New("flint: operations require private storage")
	}
	return nil
}

func (pkg Package) Register(app *laravel.Registrar) error {
	cfg := pkg.cfg
	if cfg.Retention < time.Second {
		return errors.New("flint: invalid operations retention")
	}
	if err := validateOperationDisk(app.Config(), cfg.Disk); err != nil {
		return err
	}
	if cfg.Connection == "" {
		cfg.Connection = app.Config().Queue.Default
	}
	conn, ok := app.Config().Queue.Connections[cfg.Connection]
	if !ok || conn.Driver == "sync" || conn.Driver == "discard" {
		return errors.New("flint: operations require a durable queue")
	}
	if cfg.Queue == "" {
		cfg.Queue = conn.Queue
	}
	if cfg.Queue == "" {
		cfg.Queue = "default"
	}
	if pkg.service == nil {
		return errors.New("flint: unbound operations package")
	}
	pkg.service.resolvedConnection = cfg.Connection
	pkg.service.resolvedQueue = cfg.Queue
	app.Services(pkg.service)
	app.Jobs(BackgroundJob{}, OperationNoticeJob{})
	app.Ticks(laravel.Tick{
		Name: ModuleID, Every: time.Minute, Immediately: true,
		When: func(h laravel.Host) bool {
			return h.IsWorker() && h.Connection == cfg.Connection && slices.Contains(h.Queues, cfg.Queue)
		},
		Run: func(ctx context.Context) error {
			p, err := workerService(ctx)
			if err != nil {
				return err
			}
			return p.maintainOperations(p.backgroundContext(ctx))
		},
	})
	return nil
}

// A Laravel application can outlive the panel registration that created its
// worker. Reject that service before touching a lease, an attempt or a file.
func workerService(ctx context.Context) (*Service, error) {
	p := laravel.ServicesOf[*Service](ctx)
	if !p.host.CheckApp(ctx) {
		return nil, panel.ErrPanelNotRegistered
	}
	if p.unavailable {
		return nil, panel.ErrOperationUnavailable
	}
	return p, nil
}

func (p *Service) backgroundContext(ctx context.Context) context.Context {
	return panelstore.WithPrefix(db.ReadFromWriter(ctx), p.host.Prefix())
}

// The standalone queue client already owns its configured drivers. Preserve
// cancellation and deadlines, but keep the host's logged and hidden values
// out of Laravel's serialized job envelope.
type dispatchContext struct{ context.Context } //nolint:containedctx // Implements context.Context for the duration of Dispatch.

func (dispatchContext) Value(any) any { return nil }

func withoutRequestValues(ctx context.Context) context.Context {
	return dispatchContext{ctx}
}

func (p *Service) dispatchOperationJob(ctx context.Context, job any) error {
	cfg := p.cfg
	q := queue.From(ctx)
	if cfg.Connection != "" {
		q = q.Connection(cfg.Connection)
	}
	if cfg.Queue != "" {
		q = q.OnQueue(cfg.Queue)
	}
	_, err := q.Dispatch(withoutRequestValues(ctx), job)
	return err
}
