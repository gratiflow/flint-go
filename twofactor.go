package flint

import (
	"errors"
	"slices"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/modules/hosttwofactor"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// TwoFactorConfig configures host-session two-factor authentication in Flint.
type TwoFactorConfig = hosttwofactor.Config

// TwoFactorChallengeOptions customizes the branded login challenge handlers
// returned by [TwoFactorChallenge].
type TwoFactorChallengeOptions struct {
	// RedirectTo is the fallback destination after completing the two-factor
	// challenge when no intended URL is stored in the session. Defaults to the
	// panel root URL.
	RedirectTo string
	// LoginURL is the redirect destination when no active two-factor challenge
	// is present or the challenge expired. Defaults to the panel's LoginURL.
	LoginURL string
	// RecoveryURL links to the host's verified recovery process. Supply a
	// local absolute path without a query or fragment. Empty hides the link.
	RecoveryURL string
}

// TwoFactorChallengeHandlers provides GET and POST handlers for the host
// application's "two-factor.challenge" route.
type TwoFactorChallengeHandlers = hosttwofactor.ChallengeHandlers

// TwoFactor adds host-session two-factor authentication management
// (Settings -> Two-factor authentication) backed by go.laravel.com/auth.
//
// It requires Laravel's auth.Session[U] middleware on the host application and
// cannot be combined with adminauth.Module, which provides independent MFA.
func TwoFactor[U auth.TwoFactorAuthenticatable](cfg ...TwoFactorConfig) Module {
	var resolved TwoFactorConfig
	if len(cfg) > 0 {
		resolved = cfg[0]
	}
	return hosttwofactor.New[U](resolved)
}

// WithTwoFactor enables host-session two-factor authentication inside
// [BaseModules] or [FullModules].
func WithTwoFactor[U auth.TwoFactorAuthenticatable](cfg ...TwoFactorConfig) PresetOption {
	return func(p *presetConfig) {
		p.extraModules = append(p.extraModules, TwoFactor[U](cfg...))
	}
}

// TwoFactorChallenge creates branded Flint/Guest GET and POST handlers for the
// host application's "two-factor.challenge" route.
func TwoFactorChallenge[U auth.TwoFactorAuthenticatable](
	panel *Panel, opts ...TwoFactorChallengeOptions,
) TwoFactorChallengeHandlers {
	var resolved TwoFactorChallengeOptions
	if len(opts) > 0 {
		resolved = opts[0]
	}
	chOpts := hosttwofactor.ChallengeOptions{
		RedirectTo:  resolved.RedirectTo,
		LoginURL:    resolved.LoginURL,
		RecoveryURL: resolved.RecoveryURL,
	}
	if panel != nil {
		chOpts.BasePath = panel.config.BasePath
		if chOpts.LoginURL == "" {
			chOpts.LoginURL = panel.config.LoginURL
		}
		if chOpts.RedirectTo == "" {
			chOpts.RedirectTo = panel.URL("/")
		}
		chOpts.Locales = panel.config.locales
		chOpts.TablePrefix = func() string {
			if ops := panel.operations.Load(); ops != nil && ops.prefix != "" {
				return ops.prefix
			}
			return panel.config.TablePrefix
		}
		chOpts.HasAppearance = func() bool {
			if ops := panel.operations.Load(); ops != nil {
				return ops.appearance != nil
			}
			return false
		}
		chOpts.ViteTags = panel.viteDevTags
	}
	return hosttwofactor.Challenge[U](chOpts)
}

func compileHostTwoFactorBefore(ctx *compileContext) error {
	if ctx.panel.config.independentAuth {
		return errors.New("flint: TwoFactor cannot be combined with adminauth.Module; independent authentication provides its own MFA")
	}
	feature, ok := panelweb.ModuleFeature(ctx.module).(hosttwofactor.Feature)
	if !ok || feature.Bind == nil {
		return errors.New("flint: invalid host two-factor module configuration")
	}
	hasAppearance := slices.ContainsFunc(ctx.modules, func(m Module) bool { return m.ID == panelwebAppearanceID })
	hasPersonalTheme := slices.ContainsFunc(ctx.modules, func(m Module) bool { return m.ID == "flint.theme" })
	rt := hosttwofactor.HostRuntime{
		BasePath: ctx.panel.config.BasePath,
		TablePrefix: func() string {
			if ctx.operations.prefix != "" {
				return ctx.operations.prefix
			}
			return ctx.panel.config.TablePrefix
		},
		HasAppearance:    hasAppearance,
		HasPersonalTheme: hasPersonalTheme,
		Locales:          ctx.panel.config.locales,
		ViteTags:         ctx.panel.viteDevTags,
	}
	bound, gate := feature.Bind(ctx.module, rt)
	ctx.modules[ctx.index] = bound
	if gate != nil {
		ctx.operations.hostTwoFactorGate = func(r *web.Request, routePath string, isAPIOrFile bool) *web.Response {
			return gate(r, routePath, isAPIOrFile)
		}
	}
	return nil
}

func compileHostTwoFactorAfter(ctx *compileContext) error {
	return ctx.bundle.RequirePages("flint: TwoFactor", modadminauth.AccountSecurityPage, modadminauth.GuestPage)
}
