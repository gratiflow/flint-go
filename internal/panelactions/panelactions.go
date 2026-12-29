package panelactions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	routePrefix  = "/_actions/"
	errorsKey    = "errors"
	formErrorKey = "_form"
)

// URL returns the mutation URL for a registered panel action, or an empty
// string in read-only role preview.
func URL(ctx context.Context, key string) string {
	return panelweb.MutationURL(ctx, panelweb.URL(panelweb.BasePath(ctx), routePrefix+key))
}

// Compile validates and mounts all PanelActions declared on modules.
func Compile(modules []panelweb.Module) error {
	seen := make(map[string]string)
	for i := range modules {
		mod := &modules[i]
		if len(mod.Actions) == 0 {
			continue
		}
		panelweb.MarkPanelJournalWriter(mod)
		for _, action := range mod.Actions {
			if !identifier.Field.MatchString(action.Key) || strings.TrimSpace(action.Label) == "" || action.Run == nil {
				return fmt.Errorf("flint: module %q panel action %q requires a valid key, label and Run handler", mod.ID, action.Key)
			}
			if owner, dup := seen[action.Key]; dup {
				return fmt.Errorf("flint: duplicate panel action %q in modules %q and %q", action.Key, owner, mod.ID)
			}
			input, err := laravelmodel.CompileMapActionFields(action.Fields, false)
			if err != nil {
				return fmt.Errorf("flint: module %q panel action %q: %w", mod.ID, action.Key, err)
			}
			seen[action.Key] = mod.ID
			authorize := action.Authorize
			if authorize == nil && action.Permission == "" && mod.DefaultAuthorize != nil {
				authorize = mod.DefaultAuthorize
			}
			if action.Permission != "" {
				mod.Permissions = append(mod.Permissions, action.Permission)
			}
			moduleID := mod.ID
			spec := action
			mod.Routes = append(mod.Routes, panelweb.Route{
				Method:     http.MethodPost,
				Path:       routePrefix + spec.Key,
				Permission: spec.Permission,
				Feature:    spec.Feature,
				Authorize:  authorize,
				Handler: func(r *web.Request) *web.Response {
					return run(r, moduleID, spec, input)
				},
			})
		}
	}
	return nil
}

func run(r *web.Request, moduleID string, action panelweb.PanelAction, input laravelmodel.MapActionFields) *web.Response {
	ctx := r.Context()
	if !accesscheck.AllowsMutation(ctx) {
		return panelweb.PanelRejection(r, http.StatusForbidden, "Access denied.")
	}
	var payload struct {
		Values    map[string]json.RawMessage `json:"values"`
		Confirmed bool                       `json:"confirmed"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		parsed, invalid := panelweb.ReadJSON[struct {
			Values    map[string]json.RawMessage `json:"values"`
			Confirmed bool                       `json:"confirmed"`
		}](r)
		if invalid != nil {
			return invalid
		}
		payload = parsed
	}
	if action.Confirm && len(action.Fields) == 0 && !payload.Confirmed {
		return web.JSON(map[string]any{
			errorsKey: map[string]string{formErrorKey: "Confirmation is required."},
		}).WithStatus(http.StatusUnprocessableEntity)
	}
	values, err := input.Decode(payload.Values)
	if err != nil {
		var ve *resource.ValidationError
		if errors.As(err, &ve) {
			return web.JSON(map[string]any{errorsKey: ve.Fields}).WithStatus(http.StatusUnprocessableEntity)
		}
		return panelweb.PanelRejection(r, http.StatusUnprocessableEntity, "Check the submitted fields.")
	}
	effect, err := action.Run(r, values)
	if err != nil {
		var ve *resource.ValidationError
		if errors.As(err, &ve) {
			return web.JSON(map[string]any{errorsKey: ve.Fields}).WithStatus(http.StatusUnprocessableEntity)
		}
		if errors.Is(err, resource.ErrForbidden) {
			return panelweb.PanelRejection(r, http.StatusForbidden, "Access denied.")
		}
		return web.Fail(err)
	}
	if journal, actor, source := laravelmodel.ExportJournal(ctx); journal != nil && actor.Namespace != "" && actor.Subject != "" {
		ev := audit.Event("panel.action").
			Subject(moduleID, action.Key).
			Actor(actor).
			Source(source).
			Action(action.Key).
			Outcome(audit.Success)
		_ = journal.Log(ctx, ev)
	}
	out := map[string]any{"ok": true}
	if effect != (resource.ActionEffect{}) {
		out["effect"] = effect
	}
	if effect.Notice != "" {
		tone := effect.Tone
		if tone == "" {
			tone = "success"
		}
		out["notification"] = panelweb.Notice(r, tone, effect.Notice)
	}
	return web.JSON(out)
}
