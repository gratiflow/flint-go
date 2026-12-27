package flint

import (
	"context"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/resource"
)

// BindResourceAccess obtains a fresh admission and RBAC decision for a verified
// principal in this installation. Use as api.Publication.BindAccess only when
// the publication explicitly requires the panel's staff and resource policies.
func (p *Panel) BindResourceAccess(ctx context.Context) (context.Context, error) {
	ops := p.operations.Load()
	if !p.checkRegistration(ops)(ctx) {
		return nil, ErrPanelNotRegistered
	}
	actor, err := verifiedPrincipal(ctx)
	if err != nil || !accesscheck.AllowsMutation(ctx) {
		return nil, resource.ErrForbidden
	}
	ctx = panelstore.WithPrefix(db.Writer(ctx), ops.prefix)
	if err := p.directHostPolicy(ctx, actor); err != nil {
		return nil, err
	}
	if p.config.access == nil {
		return ctx, nil
	}
	decision, err := p.operationDecision(ctx, actor)
	if err != nil {
		return nil, err
	}
	return accesscheck.Bind(ctx, decision), nil
}
