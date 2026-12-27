package flint

import (
	"context"
	"errors"
	"fmt"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/auth"

	"github.com/gratiflow/flint-go/adminauth"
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

// WithIndependentAPITokens adds personal API tokens to an adminauth panel.
// Config.Management, when set, manages administrator tokens only.
func WithIndependentAPITokens(cfg apitokens.Config) PresetOption {
	return func(p *presetConfig) {
		p.extraModules = append(p.extraModules, apitokens.IndependentModule(cfg))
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
	if feature.Independent && !ctx.panel.config.independentAuth {
		return errors.New("flint: apitokens.IndependentModule requires adminauth.Module")
	}
	if feature.Personal && !feature.Independent && ctx.panel.config.independentAuth {
		return errors.New(
			"flint: apitokens.Module cannot be combined with adminauth.Module; " +
				"use apitokens.AdminModule to manage host users' personal access tokens",
		)
	}
	hooks := inttokens.HostHooks{
		BasePath:  ctx.panel.config.BasePath,
		Security:  ctx.panel.config.adminSecurity,
		SSOOnly:   ctx.panel.config.adminSignInMode == adminauth.SignInSSOOnly,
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
	if feature.Independent && !ctx.bundle.IndependentAPITokens {
		return errors.New("flint: apitokens.IndependentModule requires independentApiTokens capability in the selected client. " +
			"Rebuild the client with the bundled SDK")
	}
	for _, page := range feature.Pages {
		if !slices.Contains(ctx.bundle.Pages, page) {
			return fmt.Errorf("flint: apitokens requires page %q in the selected client", page)
		}
	}
	return nil
}

// VerifyAdminToken verifies a raw administrator token from IndependentModule
// against this installation and its current admission policy. The caller must
// still check the returned scopes and authorize the requested operation.
func (p *Panel) VerifyAdminToken(ctx context.Context, raw string) (Principal, []string, error) {
	if !p.config.independentAuth {
		return Principal{}, nil, ErrOperationUnavailable
	}
	ops := p.operations.Load()
	if !p.checkRegistration(ops)(ctx) {
		return Principal{}, nil, ErrPanelNotRegistered
	}
	for _, module := range p.modules {
		feature, ok := panelweb.ModuleFeature(module).(inttokens.Feature)
		if ok && feature.Independent {
			return apitokens.VerifyAdminToken(ctx, raw, apitokens.AdminVerifier{
				TablePrefix: ops.prefix, Security: p.config.adminSecurity, Scopes: feature.Scopes,
				Authorize: func(c context.Context, actor Principal) error {
					// The independent directory has already verified the live
					// account, security version and MFA. A separate access module
					// or host admission callback is optional for this directory.
					if p.config.Authorize == nil && p.config.access == nil {
						return nil
					}
					if err := p.directHostPolicy(c, actor); err != nil {
						return err
					}
					if p.config.access != nil {
						_, err := p.operationDecision(c, actor)
						return err
					}
					return nil
				},
			})
		}
	}
	return Principal{}, nil, ErrOperationUnavailable
}
