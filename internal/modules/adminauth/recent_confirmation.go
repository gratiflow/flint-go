package adminauth

import (
	"context"
	"net/http"
	"strconv"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const confirmationKey = "flint.admin.confirmation"

type confirmationPolicy struct {
	*Service
	within time.Duration
}

// RecentConfirmation resolves the installed panel's own authentication policy.
// The setting and guard cannot accidentally use different MFA or SSO settings.
func RecentConfirmation(within time.Duration) (panelweb.Module, web.Middleware) {
	policy := func(r *web.Request) confirmationPolicy {
		panel := laravel.ServicesOf[interface{ Auth() FacadeService }](r)
		return confirmationPolicy{Service: panel.Auth().svc(), within: within}
	}
	form := func(r *web.Request) *web.Response { return policy(r).form(r) }
	guard := func(r *web.Request, next web.Next) *web.Response {
		if within <= 0 || authorizeConfirmation(r) != nil {
			return web.Abort(http.StatusForbidden)
		}
		return policy(r).require(r, next)
	}
	return confirmationModule(within, form), web.MiddlewareFunc(guard)
}

// Only the admitted panel principal can confirm. A host session and an
// independent session may refer to completely different people with the same ID.
func authorizeConfirmation(r *web.Request) error {
	actor, err := panelweb.VerifiedPrincipal(r.Context())
	if err != nil || !r.HasSession() || !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	if panelweb.HasServerSession(r) {
		id, _ := r.Session().Value[string](session.UserIDKey)
		_, versioned := r.Session().Value[int64](adminVersionKey)
		if actor.Namespace != panel.AdminNamespace || actor.Subject != id || !versioned || r.Session().Exists(pendingKey) {
			return resource.ErrForbidden
		}
	} else if actor.Namespace != panel.LaravelNamespace || actor.Subject != auth.ID(r) {
		return resource.ErrForbidden
	}
	return nil
}

func (p confirmationPolicy) require(r *web.Request, next web.Next) *web.Response {
	if !p.config.Enabled {
		// Ask Laravel for a decision only. A host may have its own named
		// password.confirm route, which would otherwise store an intended URL.
		check := r.WithContext(r.Context())
		check.Header = r.Header.Clone()
		check.Header.Set("Accept", "application/json")
		guard := auth.RequirePassword{Within: p.within}
		entered := false
		res := guard.Handle(check, func(*web.Request) *web.Response {
			entered = true
			return next(r)
		})
		if entered || res.Status != http.StatusLocked {
			return res
		}
	} else if stamp, ok := r.Session().Value[confirmationStamp](confirmationKey); ok {
		// Panel admission already checked the live account, MFA and provider.
		accountID, _ := r.Session().Value[string](session.UserIDKey)
		version, _ := r.Session().Value[int64](adminVersionKey)
		if stamp.valid(p, date.Now(r), accountID, version, adminauth.DocumentSessionBinding(r), adminauth.SessionSSO(r)) {
			return next(r)
		}
	}
	return confirmationRequired(r)
}

// Keep only the verified instant and its owner in the server session. The
// native session binding covers the store, cookie, session ID and account.
type confirmationStamp struct {
	At                         time.Time
	Account, Binding, Provider string
	Version                    int64
	MFA                        bool
}

func (s confirmationStamp) valid(p confirmationPolicy, now time.Time, account string, version int64,
	binding string, proof adminauth.SSOConfirmation,
) bool {
	age := now.Sub(s.At)
	if s.At.IsZero() || age < 0 || age >= p.within || account == "" || account != s.Account ||
		binding == "" || binding != s.Binding || version != s.Version || p.config.Security.MFA == MFARequired && !s.MFA {
		return false
	}
	if s.Provider == "" {
		return !p.config.SSOOnly()
	}
	// Reconfirming with the same SSO proof cannot restart either clock.
	return !proof.Social && proof.Provider == s.Provider && proof.FreshAt > 0 &&
		s.At.Equal(time.Unix(proof.FreshAt, 0)) && age < adminauth.SSOOnlyFreshWindow &&
		(p.config.Security.MFA != MFARequired || proof.MFA)
}

func (p confirmationPolicy) confirm(r *web.Request, account adminauth.Account, sso bool, form securityForm) error {
	ctx := adminauth.WithOperation(r.Context())
	stamp := confirmationStamp{
		Account: strconv.FormatInt(account.ID, 10), Version: account.SecurityVersion,
		Binding: adminauth.DocumentSessionBinding(r),
	}
	if stamp.Binding == "" {
		return adminauth.ErrInvalid
	}
	record := func(tx context.Context) error {
		stamp.MFA = adminauth.ConfirmedMFA(tx, account.ID)
		if p.config.Security.MFA == MFARequired && !stamp.MFA {
			return adminauth.ErrInvalid
		}
		return nil
	}
	if sso {
		proof := adminauth.SessionSSO(r)
		if !p.freshSSO(r, proof) {
			return adminauth.ErrInvalid
		}
		if err := adminauth.WithFreshAccountSSO(ctx, account, proof, nil, record); err != nil {
			return err
		}
		stamp.At, stamp.Provider = time.Unix(proof.FreshAt, 0).UTC(), proof.Provider
	} else {
		if err := adminauth.WithFreshAccount(ctx, account, p.config.Security, form.Current, form.Code, nil, record); err != nil {
			return err
		}
		stamp.At = date.Now(r).UTC()
	}
	// Publish only after the account transaction (including any OTP use) committed.
	r.Session().Put(confirmationKey, stamp)
	return nil
}

func (p confirmationPolicy) freshSSO(r *web.Request, proof adminauth.SSOConfirmation) bool {
	return proof.Provider != "" && !proof.Social && (p.config.Security.MFA != MFARequired || proof.MFA) &&
		adminauth.AuthorizeFreshSSO(r.Context(), proof.FreshAt) == nil &&
		date.Now(r).Sub(time.Unix(proof.FreshAt, 0)) < min(p.within, adminauth.SSOOnlyFreshWindow)
}
