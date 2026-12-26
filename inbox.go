package flint

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"

	"go.laravel.com/config"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	intadminauth "github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	inboxmod "github.com/gratiflow/flint-go/internal/modules/inbox"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

func compileInboxAfter(ctx *compileContext) error {
	feature, ok := panelweb.ModuleFeature(ctx.module).(inboxmod.Feature)
	if !ok || feature.Bind == nil {
		return nil
	}
	host := ctx.panel.inboxHost()
	host.AvailableDestinations = ctx.registry.AvailableDestinations
	ctx.operations.inbox = feature.Bind(host)
	return nil
}

// Inbox returns the personal inbox and notification preference operations for this panel.
func (p *Panel) Inbox() inbox.Service {
	return inboxmod.NewFacadeService(inboxmod.FacadeConfig{
		Contact:      p.inboxContact,
		Notify:       p.inboxNotify,
		Queue:        p.inboxQueue,
		NotifyRole:   p.inboxNotifyRole,
		QueueRole:    p.inboxQueueRole,
		NotifyAdmins: p.inboxNotifyAdmins,
		QueueAdmins:  p.inboxQueueAdmins,
		Resolve:      p.resolvePreference,
		Set:          p.setPreference,
	})
}

func (p *Panel) inboxContact(ctx context.Context) (inbox.Contact, error) {
	service, err := p.inboxService(ctx)
	if err != nil {
		return inbox.Contact{}, err
	}
	contact, err := service.Contact(ctx)
	return inbox.Contact{Name: contact.Name, Value: contact.Value}, err
}

func (p *Panel) inboxNotify(ctx context.Context, msg inbox.Message) error {
	service, err := p.inboxService(ctx)
	if err != nil {
		return err
	}
	return service.Notify(ctx, msg)
}

func (p *Panel) inboxQueue(ctx context.Context, msg inbox.Message) error {
	if !p.transportIndependentAuth() {
		return resource.ErrForbidden
	}
	service, err := p.inboxService(ctx)
	if err != nil {
		return err
	}
	return service.QueueNotification(ctx, msg)
}

func (p *Panel) inboxNotifyRole(ctx context.Context, roleID string, msg inbox.Message, scopes ...access.ScopeRef) error {
	recipients, err := p.resolveRoleRecipients(ctx, roleID, scopes)
	if err != nil {
		return err
	}
	return p.deliverInboxBatch(ctx, recipients, msg, false)
}

func (p *Panel) inboxQueueRole(ctx context.Context, roleID string, msg inbox.Message, scopes ...access.ScopeRef) error {
	if !p.transportIndependentAuth() {
		return resource.ErrForbidden
	}
	recipients, err := p.resolveRoleRecipients(ctx, roleID, scopes)
	if err != nil {
		return err
	}
	return p.deliverInboxBatch(ctx, recipients, msg, true)
}

func (p *Panel) inboxNotifyAdmins(ctx context.Context, msg inbox.Message) error {
	recipients, err := p.resolveAdminRecipients(ctx)
	if err != nil {
		return err
	}
	return p.deliverInboxBatch(ctx, recipients, msg, false)
}

func (p *Panel) inboxQueueAdmins(ctx context.Context, msg inbox.Message) error {
	if !p.transportIndependentAuth() {
		return resource.ErrForbidden
	}
	recipients, err := p.resolveAdminRecipients(ctx)
	if err != nil {
		return err
	}
	return p.deliverInboxBatch(ctx, recipients, msg, true)
}

func (p *Panel) resolveRoleRecipients(ctx context.Context, roleID string, scopes []access.ScopeRef) ([]Principal, error) {
	if p.config.access == nil {
		return nil, ErrOperationUnavailable
	}
	runtime := p.accessRuntime()
	if runtime == nil {
		return nil, access.ErrUnavailable
	}
	snapshot, err := runtime.Load(ctx)
	if err != nil {
		return nil, err
	}
	activeMembers := make(map[Principal]bool, len(snapshot.Members)+len(snapshot.Superusers))
	for _, m := range snapshot.Members {
		activeMembers[m] = true
	}
	for _, s := range snapshot.Superusers {
		activeMembers[s] = true
	}
	seen := make(map[Principal]struct{})
	var recipients []Principal
	for _, a := range snapshot.Assignments {
		if a.RoleID != roleID || !activeMembers[a.Principal] {
			continue
		}
		if len(scopes) > 0 && !a.Scope.Global() && !slices.Contains(scopes, a.Scope) {
			continue
		}
		if _, dup := seen[a.Principal]; !dup {
			seen[a.Principal] = struct{}{}
			recipients = append(recipients, a.Principal)
		}
	}
	sortPrincipals(recipients)
	return recipients, nil
}

func (p *Panel) resolveAdminRecipients(ctx context.Context) ([]Principal, error) {
	seen := make(map[Principal]struct{})
	var recipients []Principal
	add := func(pr Principal) {
		if _, dup := seen[pr]; !dup {
			seen[pr] = struct{}{}
			recipients = append(recipients, pr)
		}
	}
	if p.config.access != nil {
		runtime := p.accessRuntime()
		if runtime == nil {
			return nil, access.ErrUnavailable
		}
		snapshot, err := runtime.Load(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range snapshot.Members {
			add(m)
		}
		for _, s := range snapshot.Superusers {
			add(s)
		}
		sortPrincipals(recipients)
		return recipients, nil
	}
	if p.config.independentAuth {
		ops := p.operations.Load()
		if ops == nil || ops.app != config.From(ctx) {
			return nil, ErrPanelNotRegistered
		}
		accounts, err := intadminauth.ListAccounts(panelstore.WithPrefix(ctx, ops.prefix), false)
		if err != nil {
			return nil, err
		}
		for _, acc := range accounts {
			if !acc.Trashed {
				add(Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(acc.ID, 10)})
			}
		}
		sortPrincipals(recipients)
		return recipients, nil
	}
	return nil, ErrOperationUnavailable
}

func sortPrincipals(list []Principal) {
	slices.SortFunc(list, func(a, b Principal) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Subject, b.Subject))
	})
}

func recipientMessageKey(baseKey string, recipient Principal) string {
	suffix := panel.OperationHash(panel.PreferenceKey(recipient))
	if len(baseKey)+1+16 <= 255 {
		return baseKey + ":" + suffix[:16]
	}
	return panel.OperationHash(baseKey, suffix)
}

func (p *Panel) deliverInboxBatch(ctx context.Context, recipients []Principal, msg inbox.Message, queued bool) error {
	if err := msg.Validate(); err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}
	var errs []error
	for _, recipient := range recipients {
		perMsg := msg
		perMsg.IdempotencyKey = recipientMessageKey(msg.IdempotencyKey, recipient)
		targetCtx := WithPrincipal(ctx, recipient)
		var err error
		if queued {
			err = p.inboxQueue(targetCtx, perMsg)
		} else {
			err = p.inboxNotify(targetCtx, perMsg)
		}
		if err != nil && !errors.Is(err, resource.ErrForbidden) && !errors.Is(err, rbac.ErrDenied) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *Panel) resolvePreference(ctx context.Context, id string) (inbox.Delivery, error) {
	if p.config.notifications == nil {
		return inbox.Delivery{}, ErrOperationUnavailable
	}
	ctx, _, err := p.operationContext(ctx)
	if err != nil {
		return inbox.Delivery{}, err
	}
	principal, _ := PrincipalFrom(ctx)
	return p.config.notifications.Resolve(ctx, principal, id)
}

func (p *Panel) setPreference(ctx context.Context, id, choice string) error {
	if p.config.notifications == nil {
		return ErrOperationUnavailable
	}
	ctx, _, err := p.operationContext(ctx)
	if err != nil {
		return err
	}
	principal, _ := PrincipalFrom(ctx)
	return p.config.notifications.Set(ctx, principal, id, choice)
}

func (p *Panel) transportIndependentAuth() bool {
	return p.config.Authorize != nil || p.config.access != nil
}

func (p *Panel) inboxService(ctx context.Context) (*inboxmod.Service, error) {
	ops := p.operations.Load()
	if ops == nil || ops.app != config.From(ctx) {
		return nil, ErrPanelNotRegistered
	}
	if ops.inbox == nil {
		return nil, ErrOperationUnavailable
	}
	return ops.inbox, nil
}

func (p *Panel) inboxHost() inboxmod.Host {
	return inboxmod.Host{
		AuthorizeContext: p.inboxContext,
		IsVerifiedPanelRequest: func(ctx context.Context, principal Principal) bool {
			identity, _ := ctx.Value(verifiedPanelRequest{}).(accessIdentity)
			return identity == accessIdentity{p, principal}
		},
		Prefix: func(ctx context.Context) (string, error) {
			ops := p.operations.Load()
			if ops == nil || ops.app != config.From(ctx) {
				return "", ErrPanelNotRegistered
			}
			if ops.inbox == nil {
				return "", ErrOperationUnavailable
			}
			return ops.prefix, nil
		},
	}
}

func (p *Panel) inboxContext(ctx context.Context) (context.Context, error) {
	ops := p.operations.Load()
	if _, err := p.inboxService(ctx); err != nil {
		return nil, err
	}
	if !accesscheck.AllowsMutation(ctx) || laravelmodel.UsesSeparateWriter(ctx) {
		return nil, resource.ErrForbidden
	}
	principal, err := verifiedPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	ctx = panelstore.WithPrefix(ctx, ops.prefix)
	if identity, ok := ctx.Value(verifiedPanelRequest{}).(accessIdentity); ok && identity == (accessIdentity{p, principal}) {
		return ctx, nil
	}
	if err = p.directHostPolicy(ctx, principal); err != nil {
		return nil, err
	}
	if p.config.independentAuth {
		if principal.Namespace != panel.AdminNamespace {
			return nil, resource.ErrForbidden
		}
		if err = p.verifyUploadActor(ctx); err != nil {
			return nil, err
		}
	}
	if p.config.access != nil {
		decision, err := p.operationDecision(ctx, principal)
		if err != nil {
			return nil, err
		}
		ctx = accesscheck.Bind(ctx, decision)
		ctx = context.WithValue(ctx, operationAccessKey{}, p)
	}
	return ctx, nil
}
