package apitokens

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	localAccountRequiredText = "Set a local account password before managing API tokens here."
	tokensDisabledText       = "Personal access tokens are not enabled in this Laravel application."
	metaKeyName              = "name"
	metaKeyRevoked           = "revoked"
)

type personalHandler struct {
	currentUser ownerResolver
	cfg         Config
	hooks       HostHooks
}

type scopeView struct {
	Key          string            `json:"key"`
	Label        string            `json:"label"`
	Labels       map[string]string `json:"labels,omitempty"`
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
}

type lifetimeView struct {
	Days   int               `json:"days"`
	Label  string            `json:"label"`
	Labels map[string]string `json:"labels,omitempty"`
}

type personalTokenView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	Status     string     `json:"status"`
	RevokeURL  string     `json:"revokeUrl,omitempty"`
}

type personalScreenView struct {
	CodeLabel           string              `json:"codeLabel,omitempty"`
	FreshSSO            bool                `json:"freshSso,omitempty"`
	RequiresMFA         bool                `json:"requiresMfa,omitempty"`
	SSOReauthURL        string              `json:"ssoReauthUrl,omitempty"`
	SendCodeURL         string              `json:"sendCodeUrl,omitempty"`
	IssueURL            string              `json:"issueUrl"`
	RevokeAllURL        string              `json:"revokeAllUrl,omitempty"`
	Back                string              `json:"back"`
	BackLabel           string              `json:"backLabel"`
	CanIssue            bool                `json:"canIssue"`
	Unavailable         bool                `json:"unavailable,omitempty"`
	UnavailableReason   string              `json:"unavailableReason,omitempty"`
	AllowWildcard       bool                `json:"allowWildcard,omitempty"`
	AllowNoExpiry       bool                `json:"allowNoExpiry,omitempty"`
	DefaultLifetimeDays int                 `json:"defaultLifetimeDays"`
	MaxLifetimeDays     int                 `json:"maxLifetimeDays,omitempty"`
	Scopes              []scopeView         `json:"scopes"`
	Lifetimes           []lifetimeView      `json:"lifetimes"`
	Tokens              []personalTokenView `json:"tokens"`
}

type createTokenInput struct {
	Name     string   `json:"name"`
	Scopes   []string `json:"scopes"`
	Wildcard bool     `json:"wildcard"`
	Days     *int     `json:"days"`
	confirmation
}

type confirmation struct {
	Code    string `json:"code"`
	Current string `json:"current"`
}

func authorizePersonal(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	return nil
}

type ownerResolver func(*web.Request) (personalOwner, error)

// Each provider owns its credentials, confirmation mechanism and storage.
// Only public metadata and a one-time issuance result cross this boundary.
type personalOwner interface {
	subject() string
	configure(r *web.Request, screen *personalScreenView) error
	tokens(ctx context.Context) ([]auth.PersonalAccessToken, error)
	withConfirmation(r *web.Request, proof confirmation, apply func(context.Context) error) error
	issue(ctx context.Context, name string, scopes []string, ttl time.Duration) (auth.PersonalAccessToken, string, error)
	revoke(ctx context.Context, id int64) (string, error)
	revokeAll(ctx context.Context) (int64, error)
}

func (h *personalHandler) tokenURL(r *web.Request, suffix string) string {
	return panelweb.URL(panelweb.BasePath(r.Context()), PersonalPath+suffix)
}

func (h *personalHandler) makeTokenView(r *web.Request, tok auth.PersonalAccessToken, now time.Time) personalTokenView {
	status := statusActive
	if tok.ExpiresAt != nil && !tok.ExpiresAt.After(now) {
		status = statusExpired
	}
	idStr := strconv.FormatInt(tok.ID, 10)
	scopes := slices.Clone(tok.Scopes)
	if scopes == nil {
		scopes = []string{}
	}
	return personalTokenView{
		ID:         idStr,
		Name:       tok.Name,
		Scopes:     scopes,
		CreatedAt:  tok.CreatedAt,
		LastUsedAt: tok.LastUsedAt,
		ExpiresAt:  tok.ExpiresAt,
		Status:     status,
		RevokeURL:  panelweb.MutationURL(r.Context(), h.tokenURL(r, "/"+idStr+"/revoke")),
	}
}

func (h *personalHandler) show(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return web.Abort(http.StatusForbidden)
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return web.Abort(http.StatusUnauthorized)
		}
		return web.Fail(err)
	}
	back, backLabel := panelweb.SettingsReturn(r)
	screen := personalScreenView{
		IssueURL:            h.tokenURL(r, ""),
		Back:                back,
		BackLabel:           backLabel,
		AllowWildcard:       h.cfg.AllowWildcard,
		AllowNoExpiry:       h.cfg.AllowNoExpiry,
		DefaultLifetimeDays: h.cfg.DefaultLifetimeDays,
		MaxLifetimeDays:     h.cfg.MaxLifetimeDays,
		Scopes:              make([]scopeView, 0, len(h.cfg.Scopes)),
		Lifetimes:           make([]lifetimeView, 0, len(h.cfg.Lifetimes)),
		Tokens:              []personalTokenView{},
	}
	for _, s := range h.cfg.Scopes {
		screen.Scopes = append(screen.Scopes, scopeView(s))
	}
	for _, lt := range h.cfg.Lifetimes {
		screen.Lifetimes = append(screen.Lifetimes, lifetimeView(lt))
	}

	if err := h.populatePersonalTokens(r, user, &screen); err != nil {
		return web.Fail(err)
	}

	items, _ := panelweb.RequestSettings(r)
	return inertia.Render(PersonalPage, inertia.Props{
		"apiTokens":                screen,
		panelweb.SettingsItemsProp: items,
	}).WithHeader("Cache-Control", "private, no-store")
}

func (h *personalHandler) populatePersonalTokens(r *web.Request, user personalOwner, screen *personalScreenView) error {
	rawTokens, err := user.tokens(r)
	if err != nil {
		if !isTokensDisabledError(err) {
			return err
		}
		screen.Unavailable = true
		screen.UnavailableReason = tokensDisabledText
		return nil
	}
	now := date.Now(r)
	for i := len(rawTokens) - 1; i >= 0; i-- {
		screen.Tokens = append(screen.Tokens, h.makeTokenView(r, rawTokens[i], now))
	}
	if err := user.configure(r, screen); err != nil {
		return err
	}
	if screen.CanIssue {
		screen.RevokeAllURL = panelweb.MutationURL(r.Context(), h.tokenURL(r, "/revoke-all"))
	}
	return nil
}

func isTokensDisabledError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "m.Tokens = true") || strings.Contains(msg, "personal access tokens belong to")
}

func requireJSONPost(r *web.Request, expectBody bool) *web.Response {
	if r.Header.Get("X-Inertia") != "" || !r.ExpectsJSON() {
		return panelweb.ResponseError(r, http.StatusBadRequest, "Invalid panel request.")
	}
	rawCT := strings.TrimSpace(r.Header.Get("Content-Type"))
	if expectBody || rawCT != "" {
		ct, _, err := mime.ParseMediaType(rawCT)
		if err != nil || ct != "application/json" {
			return panelweb.ResponseError(r, http.StatusBadRequest, "Invalid panel request.")
		}
	}
	return nil
}

func (h *personalHandler) create(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, true); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		return personalFailure(r, err)
	}
	form, badJSON := panelweb.ReadJSON[createTokenInput](r)
	if badJSON != nil {
		return badJSON
	}
	var tok auth.PersonalAccessToken
	var plaintext string
	err = user.withConfirmation(r, form.confirmation, func(ctx context.Context) error {
		name := strings.TrimSpace(form.Name)
		if name == "" || utf8.RuneCountInString(name) > maxTokenNameLength {
			return inputError("Enter a token name between 1 and 80 characters.")
		}
		scopes, scopeMsg := h.validateScopes(form.Scopes, form.Wildcard)
		if scopeMsg != "" {
			return inputError(scopeMsg)
		}
		days, daysMsg := h.validateLifetime(form.Days)
		if daysMsg != "" {
			return inputError(daysMsg)
		}
		var issueErr error
		tok, plaintext, issueErr = user.issue(ctx, name, scopes, time.Duration(days)*24*time.Hour)
		return issueErr
	})
	if err != nil {
		return personalFailure(r, err)
	}
	h.recordAudit(r, "api_token.created", strconv.FormatInt(tok.ID, 10), map[string]any{
		metaKeyName: tok.Name,
		"scopes":    strings.Join(tok.Scopes, ","),
	})

	record := h.makeTokenView(r, tok, date.Now(r))
	return web.JSON(map[string]any{
		"ok":     true,
		"token":  plaintext,
		"record": record,
	}).WithStatus(http.StatusCreated).
		WithHeader("Cache-Control", "private, no-store").
		WithHeader("Referrer-Policy", "no-referrer")
}

func (h *personalHandler) revoke(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, false); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		return personalFailure(r, err)
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	}
	name, err := user.revoke(r, id)
	if err != nil {
		return personalFailure(r, err)
	}
	h.recordAudit(r, "api_token.revoked", strconv.FormatInt(id, 10), map[string]any{
		metaKeyName: name,
	})
	return web.JSON(map[string]any{"ok": true}).WithHeader("Cache-Control", "private, no-store")
}

func (h *personalHandler) revokeAll(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, true); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		return personalFailure(r, err)
	}
	form, badJSON := panelweb.ReadJSON[confirmation](r)
	if badJSON != nil {
		return badJSON
	}
	var revoked int64
	err = user.withConfirmation(r, form, func(ctx context.Context) error {
		var revokeErr error
		revoked, revokeErr = user.revokeAll(ctx)
		return revokeErr
	})
	if err != nil {
		return personalFailure(r, err)
	}
	if revoked > 0 {
		h.recordAudit(r, "api_token.revoked_all", user.subject(), map[string]any{
			metaKeyRevoked: revoked,
		})
	}
	return web.JSON(map[string]any{"ok": true, metaKeyRevoked: revoked}).WithHeader("Cache-Control", "private, no-store")
}

type inputError string

func (e inputError) Error() string { return string(e) }

func personalFailure(r *web.Request, err error) *web.Response {
	if msg, ok := errors.AsType[inputError](err); ok {
		return panelweb.ResponseError(r, http.StatusUnprocessableEntity, string(msg))
	}
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
	case errors.Is(err, resource.ErrNotFound):
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	case isTokensDisabledError(err):
		return panelweb.ResponseError(r, http.StatusServiceUnavailable, tokensDisabledText)
	default:
		return web.Fail(err)
	}
}

func (h *personalHandler) validateScopes(selected []string, wildcard bool) ([]string, string) {
	if wildcard || slices.Contains(selected, "*") {
		if !h.cfg.AllowWildcard {
			return nil, "Full-access tokens are disabled for this panel."
		}
		return []string{"*"}, ""
	}
	if len(selected) == 0 {
		return nil, "Select at least one token scope."
	}
	allowed := make(map[string]bool, len(h.cfg.Scopes))
	for _, s := range h.cfg.Scopes {
		allowed[s.Key] = true
	}
	clean := make([]string, 0, len(selected))
	seen := make(map[string]bool, len(selected))
	for _, raw := range selected {
		key := strings.TrimSpace(raw)
		if !allowed[key] {
			return nil, "One or more selected scopes are not allowed."
		}
		if !seen[key] {
			seen[key] = true
			clean = append(clean, key)
		}
	}
	return clean, ""
}

func (h *personalHandler) validateLifetime(daysPtr *int) (int, string) {
	days := h.cfg.DefaultLifetimeDays
	if daysPtr != nil {
		days = *daysPtr
	}
	if days < 0 {
		return 0, "Choose a valid token lifetime."
	}
	if days == 0 && !h.cfg.AllowNoExpiry {
		return 0, "Non-expiring tokens are disabled for this panel."
	}
	if days > 0 && h.cfg.MaxLifetimeDays > 0 && days > h.cfg.MaxLifetimeDays {
		return 0, "Selected token lifetime exceeds the allowed maximum."
	}
	for _, lt := range h.cfg.Lifetimes {
		if lt.Days == days {
			return days, ""
		}
	}
	return 0, "Choose one of the allowed token lifetimes."
}

func (h *personalHandler) recordAudit(r *web.Request, kind, recordID string, meta map[string]any) {
	recordTokenAudit(r, h.hooks.Journal, ModuleID, kind, recordID, meta)
}

func recordTokenAudit(
	r *web.Request, journalFn func() *audit.Journal, resourceName, kind, recordID string, meta map[string]any,
) {
	if journalFn == nil {
		return
	}
	j := journalFn()
	if j == nil {
		return
	}
	principal, err := panelweb.VerifiedPrincipal(r.Context())
	if err != nil {
		return
	}
	actor := audit.Actor{Namespace: principal.Namespace, Subject: principal.Subject, Kind: "user"}
	if principal.Namespace == panel.AdminNamespace {
		actor.Kind = "admin"
	}
	if err := j.Append(r.Context(), audit.Entry{
		Kind:     kind,
		Resource: resourceName,
		RecordID: recordID,
		Action:   kind,
		Source:   audit.Panel,
		Outcome:  audit.Success,
		Actor:    actor,
		Metadata: meta,
	}); err != nil {
		r.Report(err)
	}
}
