package hosttwofactor

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/urls"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/locale"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// ChallengeOptions configures the branded host two-factor challenge handlers.
type ChallengeOptions struct {
	RedirectTo    string
	LoginURL      string
	RecoveryURL   string
	BasePath      string
	TablePrefix   func() string
	HasAppearance func() bool
	Locales       locale.Options
	ViteTags      func(context.Context) (template.HTML, error)
}

// A recovery link is static configuration, never a proof or a return URL.
func recoveryPath(path string) string {
	u, err := url.Parse(path)
	if err != nil || !panelweb.LocalURL(path) || !panelweb.LocalURL(u.Path) || u.EscapedPath() != path {
		return ""
	}
	return path
}

// ChallengeHandlers exposes GET and POST handlers for the host's
// "two-factor.challenge" route.
type ChallengeHandlers struct {
	Show   func(*web.Request) *web.Response
	Submit func(*web.Request) *web.Response
}

type challengeForm struct {
	Code string `json:"code"`
}

func challengedUser[U auth.TwoFactorAuthenticatable](r *web.Request) (user *U, ok bool, err error) {
	defer func() {
		if recover() != nil {
			user, ok, err = nil, false, nil
		}
	}()
	u, err := auth.ChallengedUser[U](r)
	return u, true, err
}

type challengeHandler[U auth.TwoFactorAuthenticatable] struct {
	opts       ChallengeOptions
	basePath   string
	redirectTo string
	loginURL   string
}

// Challenge returns branded Flint/Guest handlers for the host application's
// "two-factor.challenge" route.
func Challenge[U auth.TwoFactorAuthenticatable](opts ChallengeOptions) ChallengeHandlers {
	basePath := opts.BasePath
	if basePath == "" || !panelweb.LocalURL(basePath) {
		basePath = panelweb.PanelPath
	}
	redirectTo := panelweb.URL(basePath, "/")
	if candidate := strings.TrimSpace(opts.RedirectTo); candidate != "" && panelweb.LocalURL(candidate) {
		redirectTo = candidate
	}
	var loginURL string
	if candidate := strings.TrimSpace(opts.LoginURL); candidate != "" && panelweb.LocalURL(candidate) {
		loginURL = candidate
	}
	h := &challengeHandler[U]{
		opts:       opts,
		basePath:   basePath,
		redirectTo: redirectTo,
		loginURL:   loginURL,
	}
	return ChallengeHandlers{Show: h.show, Submit: h.submit}
}

func (h *challengeHandler[U]) resolveLoginURL(r *web.Request) string {
	if h.loginURL != "" {
		return h.loginURL
	}
	if link, err := urls.Route(r, "login"); err == nil && link != "" {
		root := strings.TrimSuffix(urls.To(r, "/"), "/")
		path, ok := strings.CutPrefix(link, root)
		if !ok {
			path = link
		}
		if path == "" {
			path = "/"
		}
		if panelweb.LocalURL(path) {
			return path
		}
	}
	return "/login"
}

func (h *challengeHandler[U]) render(r *web.Request, notice, message string, retryAfter, status int) *web.Response {
	prefix := panelstore.DefaultPrefix
	if h.opts.TablePrefix != nil {
		if p := h.opts.TablePrefix(); p != "" {
			prefix = p
		}
	}
	hasAppearance := h.opts.HasAppearance != nil && h.opts.HasAppearance()
	var viteTags template.HTML
	if h.opts.ViteTags != nil {
		viteTags, _ = h.opts.ViteTags(r.Context())
	}
	links := []modadminauth.GuestDocumentLink{}
	if path := recoveryPath(h.opts.RecoveryURL); path != "" {
		links = append(links, modadminauth.GuestDocumentLink{URL: path, Label: "I lost my phone"})
	}
	links = append(links, modadminauth.GuestDocumentLink{URL: h.resolveLoginURL(r), Label: "Back to sign in"})
	return modadminauth.RenderGuestSecurityDocument(r, modadminauth.GuestDocumentOptions{
		Title:             "Two-step verification",
		Summary:           "Enter a verification code from your authenticator app or a saved recovery code.",
		Notice:            notice,
		Message:           message,
		RetryAfterSeconds: retryAfter,
		Utilities:         true,
		PrivateReferrer:   true,
		Status:            status,
		BasePath:          h.basePath,
		TablePrefix:       prefix,
		HasAppearance:     hasAppearance,
		Locales:           h.opts.Locales,
		ViteTags:          viteTags,
		Forms: []modadminauth.GuestDocumentForm{{
			Action: r.URL.EscapedPath(),
			Submit: "Verify",
			Fields: []modadminauth.GuestDocumentField{{
				Name:  codeField,
				Label: "Verification or recovery code",
				Auto:  "one-time-code",
				Max:   32,
			}},
		}},
		Links: links,
	})
}

func (h *challengeHandler[U]) requireChallenged(r *web.Request) (*U, *web.Response) {
	user, ok, err := challengedUser[U](r)
	if !ok {
		return nil, web.Fail(errors.New("flint: TwoFactorChallenge requires auth.Session for the matching user type"))
	}
	if err != nil {
		return nil, web.Fail(err)
	}
	if user == nil {
		target := h.resolveLoginURL(r)
		if r.Header.Get("X-Inertia") != "" {
			return nil, inertia.Location(target).WithHeader("Vary", "X-Inertia")
		}
		return nil, web.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	return user, nil
}

func (h *challengeHandler[U]) show(r *web.Request) *web.Response {
	if _, failed := h.requireChallenged(r); failed != nil {
		return failed
	}
	var notice string
	if r.HasSession() {
		notice, _ = r.Session().Value[string]("status")
	}
	return h.render(r, notice, "", 0, http.StatusOK)
}

func (h *challengeHandler[U]) submit(r *web.Request) *web.Response {
	if res := modadminauth.RejectNonDocumentPost(r); res != nil {
		return res
	}
	if _, failed := h.requireChallenged(r); failed != nil {
		return failed
	}
	var form challengeForm
	if err := r.BindInto(&form); err != nil || strings.TrimSpace(form.Code) == "" {
		return h.render(r, "", invalidCodeMsg, 0, http.StatusUnprocessableEntity)
	}
	if err := auth.CompleteTwoFactorChallenge(r, strings.TrimSpace(form.Code)); err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Redirect(h.resolveLoginURL(r)).WithStatus(http.StatusSeeOther)
		}
		tfErr := parseTwoFactorError(r, err)
		return copyHeaders(h.render(r, "", tfErr.message, tfErr.retryAfter, tfErr.status), tfErr.headers)
	}
	return auth.RedirectIntended(h.redirectTo)
}
