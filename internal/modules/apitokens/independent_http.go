package apitokens

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/session"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	codePath         = "/code"
	noSSOText        = "API token issuance requires a local password or a fresh SSO sign-in."
	freshSSOText     = "Sign in again with SSO before managing API tokens."
	invalidProofText = "The provided password or verification code is incorrect."
)

type independentOwner struct {
	account  adminauth.Account
	security adminauth.Settings
	useSSO   bool
}

func (h HostHooks) independentAccount(r *web.Request) (personalOwner, error) {
	actor, err := panelweb.VerifiedPrincipal(r.Context())
	if err != nil || actor.Namespace != panel.AdminNamespace || !r.HasSession() {
		return nil, auth.ErrUnauthenticated
	}
	id, valid := parsePositiveDecimalID(actor.Subject)
	subject, _ := r.Session().Value[string](session.UserIDKey)
	if !valid || actor.Subject != strconv.FormatInt(id, 10) || actor.Subject != subject {
		return nil, auth.ErrUnauthenticated
	}
	account, err := adminauth.Find(r.Context(), id)
	if err != nil && !db.IsNotFound(err) {
		return nil, err
	}
	version, ok := r.Session().Value[int64](adminauth.SessionVersionKey)
	if err != nil || !ok || version != account.SecurityVersion || account.NeedsEmail(h.Security) {
		return nil, auth.ErrUnauthenticated
	}
	password, err := adminauth.HasPassword(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return independentOwner{account: account, security: h.Security, useSSO: h.SSOOnly || !password}, nil
}

func (a independentOwner) subject() string { return strconv.FormatInt(a.account.ID, 10) }

func freshSSO(r *web.Request) (int64, string) {
	binding, ok := r.Session().Value[struct {
		Provider string
		Social   bool
	}](adminauth.SSOSessionKey)
	if !ok || binding.Provider == "" || binding.Social {
		return 0, ""
	}
	path := "/auth/sso?fresh=1"
	if binding.Provider != adminauth.DefaultSSOProvider {
		path += "&provider=" + url.QueryEscape(binding.Provider)
	}
	at, _ := r.Session().Value[int64](adminauth.SSOFreshAtKey)
	return at, panelweb.URL(panelweb.BasePath(r.Context()), path)
}

func (a independentOwner) configure(r *web.Request, screen *personalScreenView) error {
	if a.useSSO {
		at, link := freshSSO(r)
		screen.FreshSSO = adminauth.AuthorizeFreshSSO(r.Context(), at) == nil
		screen.CanIssue = screen.FreshSSO
		if link == "" {
			screen.UnavailableReason = noSSOText
		} else if !screen.FreshSSO {
			screen.UnavailableReason, screen.SSOReauthURL = freshSSOText, link
		}
		return nil
	}
	factor, err := adminauth.FactorControls(r.Context(), a.security, a.account.ID)
	if err != nil {
		return err
	}
	screen.CanIssue = !factor.Locked
	screen.RequiresMFA = factor.CodeLabel != ""
	screen.CodeLabel = factor.CodeLabel
	if factor.Locked {
		screen.UnavailableReason = factor.Status
	}
	if factor.SendCode {
		screen.SendCodeURL = panelweb.URL(panelweb.BasePath(r.Context()), PersonalPath+codePath)
	}
	return nil
}

func (a independentOwner) withConfirmation(r *web.Request, proof confirmation, apply func(context.Context) error) error {
	ctx := adminauth.WithOperation(r.Context())
	if a.useSSO {
		at, link := freshSSO(r)
		if link == "" {
			return inputError(noSSOText)
		}
		err := adminauth.WithFreshAccountSSO(ctx, a.account, at, nil, apply)
		if adminauth.IsDenied(err) {
			return inputError(freshSSOText)
		}
		return err
	}
	err := adminauth.WithFreshAccount(ctx, a.account, a.security, proof.Current, proof.Code, nil, apply)
	if adminauth.IsDenied(err) {
		return inputError(invalidProofText)
	}
	return err
}

func (h HostHooks) sendCode(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) || h.SSOOnly {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if fail := requireJSONPost(r, true); fail != nil {
		return fail
	}
	form, fail := panelweb.ReadJSON[confirmation](r)
	if fail != nil {
		return fail
	}
	owner, err := h.independentAccount(r)
	if err != nil {
		return personalFailure(r, err)
	}
	a, ok := owner.(independentOwner)
	if !ok || a.useSSO {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	err = adminauth.BeginReauth(r.Context(), h.Security, a.account, form.Current)
	if errors.Is(err, adminauth.ErrSendLimited) {
		return panelweb.ResponseError(r, http.StatusTooManyRequests, "Too many requests. Please try again later.")
	}
	if adminauth.IsDenied(err) {
		return personalFailure(r, inputError(invalidProofText))
	}
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]bool{"ok": true}).WithHeader("Cache-Control", "private, no-store")
}
