package operations

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

func (p *Service) externalRoutes() []panelweb.Route {
	var routes []panelweb.Route
	for _, action := range []string{externalCancel, externalRetry} {
		if slices.ContainsFunc(p.cfg.ExternalSources, func(s ExternalSource) bool {
			return s.command(action) != nil
		}) {
			routes = append(routes, panelweb.APIRoute(panelweb.Route{
				Method: http.MethodPost, Path: operationDetail + "/" + action, Handler: p.externalCommand(action),
			}))
		}
	}
	return routes
}

func (p *Service) externalCommand(action string) web.Handler {
	return func(r *web.Request) *web.Response {
		ctx, owner, err := p.operationActor(r.Context())
		if err != nil {
			return operationError(err)
		}
		if failure := scopeFailure(r, operationScopeTag(ctx, owner)); failure != nil {
			return failure
		}
		if !r.IsJSON() {
			return operationError(resource.ErrInvalidQuery)
		}
		if _, failure := panelweb.ReadJSON[struct{}](r); failure != nil {
			return failure
		}
		token, err := openExternal(ctx, r.PathValue("id"), p.externalBinding(ctx, owner), action)
		if err != nil {
			return operationError(resource.ErrNotFound)
		}
		for _, source := range p.cfg.ExternalSources {
			if source.ID == token.Position.Source {
				if err = source.dispatch(ctx, owner.externalActor(), token); err != nil {
					return externalFailure(err)
				}
				return operationJSON(map[string]bool{"ok": true})
			}
		}
		return operationError(resource.ErrNotFound)
	}
}

func (s ExternalSource) dispatch(ctx context.Context, actor ExternalActor, token externalToken) error {
	command := s.command(token.Action)
	if s.ID != token.Position.Source || s.Read == nil || command == nil {
		return resource.ErrForbidden
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.Authorize(ctx, actor); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	item, err := s.Read(ctx, actor, token.Position.ID)
	if err != nil {
		return err
	}
	if !item.valid() || item.ID != token.Position.ID || item.CreatedAt.UnixNano() != token.Position.Time ||
		item.Status != token.Status {
		return ErrOperationConflict
	}
	if !item.allows(token.Action) {
		return resource.ErrForbidden
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return command(ctx, actor, item.ID)
}

func externalFailure(err error) *web.Response {
	switch {
	case errors.Is(err, rbac.ErrUnavailable):
		return operationError(rbac.ErrUnavailable)
	case panelweb.UnavailableOwner(err):
		return operationError(resource.ErrForbidden)
	case errors.Is(err, resource.ErrNotFound):
		return operationError(resource.ErrNotFound)
	case errors.Is(err, ErrOperationConflict):
		return operationError(ErrOperationConflict)
	default:
		return operationJSON(map[string]string{opCode: OperationFailed}).WithStatus(http.StatusServiceUnavailable)
	}
}
