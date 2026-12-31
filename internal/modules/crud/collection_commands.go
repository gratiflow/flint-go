package crud

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const collectionActionPath = "/collection-actions/"

// Concrete paths let protected actions and legacy Run keep independent
// middleware, including when a host POST route has an overlapping wildcard.
func (h resourceHandler) installCollectionRoutes(module *panelweb.Module, list panelweb.Route, extended bool) {
	if !extended {
		h.installCommandRoute(module, collectionActionPath, h.operations.CollectionKeys, h.runCollectionAction)
		return
	}
	commands, ok := h.resource.(laravelmodel.CollectionCommands)
	if !ok {
		return
	}
	for _, key := range h.operations.CollectionKeys {
		run := func(r *web.Request) *web.Response {
			r.SetPathValue("action", key)
			return h.runCollectionAction(r)
		}
		route := panelweb.Route{Method: http.MethodPost, Path: h.base + collectionActionPath + key, Handler: run}
		if commands.UsesCollectionCommand(key) {
			route = panelweb.CollectionCommand(route, list)
		}
		module.Routes = append(module.Routes, route)
	}
}

func (h resourceHandler) bindCollectionAction(r *web.Request, a *laravelmodel.CollectionActionInfo, q resource.Query) error {
	a.URL = panelweb.MutationURL(r.Context(), h.collectionURL(r)+collectionActionPath+a.Key)
	if !a.Plan && len(a.Selection) == 0 {
		return nil
	}
	commands, ok := h.resource.(laravelmodel.CollectionCommands)
	if !ok {
		return resource.ErrNotFound
	}
	return commands.BindCollectionAction(r, panelweb.BasePath(r.Context()), a, q)
}

// DescribeCollectionAction projects a list command on a registered host page.
func DescribeCollectionAction(
	r *web.Request, model laravelmodel.Compiled, key string, q resource.Query,
) (*laravelmodel.CollectionActionInfo, error) {
	ca, ok := model.(laravelmodel.CollectionActionExecutable)
	if !ok {
		return nil, resource.ErrNotFound
	}
	def := model.Definition()
	if _, err := panelweb.ResourceLink(def.Key).URL(r.Context()); err != nil {
		if errors.Is(err, rbac.ErrUnavailable) {
			return nil, err
		}
		if errors.Is(err, resource.ErrNotFound) || errors.Is(err, resource.ErrForbidden) {
			return nil, nil //nolint:nilnil // Inaccessible actions are hidden on host pages.
		}
		return nil, err
	}
	items, err := ca.AuthorizedCollectionActions(r)
	if err != nil {
		return nil, err
	}
	h := resourceHandler{base: "/" + def.Key, resource: model, targets: panelweb.ResourceTargets(model, def.Key)}
	for _, item := range items {
		if item.Key == key {
			if err := h.bindCollectionAction(r, &item, q); err != nil {
				return nil, err
			}
			return &item, nil
		}
	}
	return nil, nil //nolint:nilnil // No matching authorized action.
}

func (h resourceHandler) runCollectionCommand(r *web.Request, commands laravelmodel.CollectionCommands) *web.Response {
	if r.Body == nil {
		return h.resourceError(r, resource.ErrInvalidQuery)
	}
	raw, invalid := panelweb.ReadJSON[json.RawMessage](r)
	if invalid != nil {
		return invalid
	}
	var cmd laravelmodel.CollectionCommand
	// Reject duplicate and unknown keys, including differently cased aliases.
	if err := jsonv2.Unmarshal(raw, &cmd, jsonv2.RejectUnknownMembers(true)); err != nil {
		return panelweb.CodedResponseError(r, http.StatusBadRequest, "invalid_request", "Invalid panel request.")
	}
	key := r.PathValue("action")
	result, err := commands.DispatchCollection(r, panelweb.BasePath(r.Context()), key, cmd)
	if err != nil {
		if errors.Is(err, rbac.ErrUnavailable) {
			return h.resourceError(r, err)
		}
		var conflict *resource.ConflictError
		if errors.Is(err, laravelmodel.ErrPlanChanged) || errors.As(err, &conflict) {
			if cmd.Confirmation != "" {
				return panelweb.CodedResponseError(r, http.StatusConflict, "plan_changed", "The data changed. Calculate again.")
			}
			return panelweb.CodedResponseError(r, http.StatusConflict, "selection_changed", "The selection changed. Refresh the list.")
		}
		return h.resourceError(r, err)
	}
	if result.Plan != nil {
		return web.JSON(result.Plan)
	}
	if !result.Replayed {
		h.logCollectionAction(r, key)
	}
	if result.Replayed {
		result.Effect.Committed = false
	}
	return h.collectionEffectResponse(r, result.Effect, "")
}
