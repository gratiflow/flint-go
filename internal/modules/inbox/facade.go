package inbox

import (
	"context"

	"github.com/gratiflow/flint-go/internal/modules/notifprefs"
	"github.com/gratiflow/flint-go/internal/rbac"
)

// FacadeService exposes personal notification delivery and channel preference operations.
type FacadeService struct {
	buildText    func(context.Context) (Text, error)
	contact      func(ctx context.Context) (notifprefs.Contact, error)
	notify       func(ctx context.Context, draft Draft) error
	queue        func(ctx context.Context, draft Draft) error
	notifyRole   func(ctx context.Context, roleID string, draft Draft, scopes ...rbac.ScopeRef) error
	queueRole    func(ctx context.Context, roleID string, draft Draft, scopes ...rbac.ScopeRef) error
	notifyAdmins func(ctx context.Context, draft Draft) error
	queueAdmins  func(ctx context.Context, draft Draft) error
	resolve      func(ctx context.Context, id string) (notifprefs.Delivery, error)
	set          func(ctx context.Context, id, choice string) error
}

// FacadeConfig binds panel-owned inbox and preference callbacks into a FacadeService.
type FacadeConfig struct {
	Contact      func(ctx context.Context) (notifprefs.Contact, error)
	Notify       func(ctx context.Context, draft Draft) error
	Queue        func(ctx context.Context, draft Draft) error
	NotifyRole   func(ctx context.Context, roleID string, draft Draft, scopes ...rbac.ScopeRef) error
	QueueRole    func(ctx context.Context, roleID string, draft Draft, scopes ...rbac.ScopeRef) error
	NotifyAdmins func(ctx context.Context, draft Draft) error
	QueueAdmins  func(ctx context.Context, draft Draft) error
	Resolve      func(ctx context.Context, id string) (notifprefs.Delivery, error)
	Set          func(ctx context.Context, id, choice string) error
}

// NewFacadeService binds panel-owned inbox and preference operations to a value facade.
func NewFacadeService(cfg FacadeConfig) FacadeService {
	return FacadeService{
		contact: cfg.Contact, notify: cfg.Notify, queue: cfg.Queue,
		notifyRole: cfg.NotifyRole, queueRole: cfg.QueueRole,
		notifyAdmins: cfg.NotifyAdmins, queueAdmins: cfg.QueueAdmins,
		resolve: cfg.Resolve, set: cfg.Set,
	}
}

// WithText returns a copy that builds both text fields once per admitted
// recipient, before delivery or enqueueing. Use the supplied recipient context
// for authorization and translations. A new send runs build again, so avoid
// irreversible side effects. Passing nil restores ordinary message delivery.
func (s FacadeService) WithText(build func(context.Context) (Text, error)) FacadeService {
	s.buildText = build
	return s
}

func (s FacadeService) draft(msg Message) Draft {
	return Draft{Message: msg, BuildText: s.buildText}
}

// Contact returns a native verified destination for notification preferences.
// Bind the recipient, not the user who generated the event, to the application context.
func (s FacadeService) Contact(ctx context.Context) (notifprefs.Contact, error) {
	return s.contact(ctx)
}

// Notify delivers to the verified recipient bound to ctx. On the same database
// it participates in an existing transaction. No queue or external provider is needed.
func (s FacadeService) Notify(ctx context.Context, msg Message) error {
	return s.notify(ctx, s.draft(msg))
}

// Queue enqueues a native Laravel notification. Workers must have a
// transport-independent admission policy and the same inbox module.
func (s FacadeService) Queue(ctx context.Context, msg Message) error {
	return s.queue(ctx, s.draft(msg))
}

// NotifyRole delivers msg synchronously to every active member holding roleID
// (optionally narrowed by scopes), deduplicating recipients and deriving
// deterministic per-recipient idempotency keys.
func (s FacadeService) NotifyRole(ctx context.Context, roleID string, msg Message, scopes ...rbac.ScopeRef) error {
	return s.notifyRole(ctx, roleID, s.draft(msg), scopes...)
}

// QueueRole enqueues msg for every active member holding roleID (optionally
// narrowed by scopes), deduplicating recipients and deriving deterministic keys.
func (s FacadeService) QueueRole(ctx context.Context, roleID string, msg Message, scopes ...rbac.ScopeRef) error {
	return s.queueRole(ctx, roleID, s.draft(msg), scopes...)
}

// NotifyAdmins delivers msg synchronously to all active panel administrators.
func (s FacadeService) NotifyAdmins(ctx context.Context, msg Message) error {
	return s.notifyAdmins(ctx, s.draft(msg))
}

// QueueAdmins enqueues msg for all active panel administrators.
func (s FacadeService) QueueAdmins(ctx context.Context, msg Message) error {
	return s.queueAdmins(ctx, s.draft(msg))
}

// ResolvePreference looks up the current principal's policy before the host
// constructs its usual notification.Messages and calls notification.Send/Queue.
// Use the panel application's context and a verified recipient principal, with
// the same transport-independent admission policy required by other Go operations.
func (s FacadeService) ResolvePreference(ctx context.Context, id string) (notifprefs.Delivery, error) {
	return s.resolve(ctx, id)
}

// SetPreference changes an event choice for the verified principal
// on the panel application's context. The host must authenticate the acting
// account before binding the principal and enforce CSRF on its own HTTP form.
// It does not send a message. Use inbox.Default or inbox.Off to
// restore the project default or turn off an optional event.
func (s FacadeService) SetPreference(ctx context.Context, id, choice string) error {
	return s.set(ctx, id, choice)
}
