package flint

import (
	"context"
	"errors"
	"fmt"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/auth"

	"github.com/gratiflow/flint-go/apitokens"
	inttokens "github.com/gratiflow/flint-go/internal/modules/apitokens"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// WithAPITokens enables personal self-service API tokens (and optional admin
// token management) inside [BaseModules] or [FullModules].
func WithAPITokens[U auth.Authenticatable](cfg apitokens.Config) PresetOption {
	return func(p *presetConfig) {
		p.extraModules = append(p.extraModules, apitokens.Module[U](cfg))
	}
}

// WithAPITokenManagement enables admin management of personal_access_tokens
// inside [BaseModules] or [FullModules]. Works in both host-auth and
// independent-auth panels.
func WithAPITokenManagement(cfg apitokens.ManagementConfig) PresetOption {
	return func(p *presetConfig) {
		p.extraModules = append(p.extraModules, apitokens.AdminModule(cfg))
	}
}

func compileAPITokensBefore(ctx *compileContext) error {
	feature, ok := panelweb.ModuleFeature(ctx.module).(inttokens.Feature)
	if !ok || feature.Bind == nil {
		return errors.New("flint: invalid apitokens module configuration")
	}
	if feature.Personal && ctx.panel.config.independentAuth {
		return errors.New(
			"flint: apitokens.Module cannot be combined with adminauth.Module; " +
				"use apitokens.AdminModule to manage host users' personal access tokens",
		)
	}
	hooks := inttokens.HostHooks{
		BasePath:  ctx.panel.config.BasePath,
		HasAccess: ctx.panel.config.access != nil,
		Can:       func(c context.Context, perm string) bool { return Can(c, perm) },
		Journal:   func() *audit.Journal { return ctx.panel.config.Journal },
	}
	bound, err := feature.Bind(ctx.module, hooks)
	if err != nil {
		return err
	}
	ctx.modules[ctx.index] = bound
	return nil
}

func compileAPITokensAfter(ctx *compileContext) error {
	if ctx.bundle.DevHMR {
		return nil
	}
	feature, ok := panelweb.ModuleFeature(ctx.module).(inttokens.Feature)
	if !ok {
		return nil
	}
	for _, page := range feature.Pages {
		if !slices.Contains(ctx.bundle.Pages, page) {
			return fmt.Errorf("flint: apitokens requires page %q in the selected client", page)
		}
	}
	return nil
}
