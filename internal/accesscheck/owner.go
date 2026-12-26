package accesscheck

import (
	"context"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

// IndependentOwner requires an unrestricted independent account and a fresh
// system-role grant from the request's existing generation.
func IndependentOwner(ctx context.Context) error {
	d, ok := From(ctx).(interface {
		Principal() panel.Principal
		Superuser() (bool, error)
	})
	if !ok || !AllowsMutation(ctx) || d.Principal().Namespace != panel.AdminNamespace {
		return resource.ErrForbidden
	}
	owner, err := d.Superuser()
	if err != nil {
		return err
	}
	if !owner {
		return resource.ErrForbidden
	}
	return nil
}

// IndependentCapability requires an unrestricted independent account that is
// either an active owner or holds global access.manage or permission.
func IndependentCapability(ctx context.Context, permission string) error {
	d, ok := From(ctx).(interface {
		Decision
		Principal() panel.Principal
		Superuser() (bool, error)
	})
	if !ok || !AllowsMutation(ctx) || d.Principal().Namespace != panel.AdminNamespace {
		return resource.ErrForbidden
	}
	if owner, err := d.Superuser(); err == nil && owner {
		return nil
	}
	if d.Check(ctx, rbac.AccessManage) == nil {
		return nil
	}
	if permission != "" && d.Check(ctx, permission) == nil {
		return nil
	}
	return resource.ErrForbidden
}
