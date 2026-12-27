package apitokens

import (
	"context"
	"errors"
	"fmt"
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

type personalHandler[U auth.Authenticatable] struct {
	cfg   Config
	hooks HostHooks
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
	Current  string   `json:"current"`
}

type revokeAllInput struct {
	Current string `json:"current"`
}

func authorizePersonal(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	return nil
}

func guardUser[U auth.Authenticatable](ctx context.Context) (user *U, ok bool) {
	defer func() {
		if recover() != nil {
			user, ok = nil, false
		}
	}()
	return auth.User[U](ctx), true
}

func (h *personalHandler[U]) currentUser(r *web.Request) (*U, error) {
	user, ok := guardUser[U](r.Context())
	if !ok {
		return nil, errors.New("flint/apitokens: self-service API tokens require auth.Session for the matching user type")
	}
	if user == nil {
		return nil, auth.ErrUnauthenticated
	}
	return user, nil
}

func (h *personalHandler[U]) tokenURL(r *web.Request, suffix string) string {
	return panelweb.URL(panelweb.BasePath(r.Context()), PersonalPath+suffix)
}

func (h *personalHandler[U]) makeTokenView(r *web.Request, tok auth.PersonalAccessToken, now time.Time) personalTokenView {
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

func (h *personalHandler[U]) show(r *web.Request) *web.Response {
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

func (h *personalHandler[U]) populatePersonalTokens(r *web.Request, user *U, screen *personalScreenView) error {
	rawTokens, err := safeListPersonalTokens(r, user)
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
	if (*user).AuthPassword() == "" {
		screen.UnavailableReason = localAccountRequiredText
		return nil
	}
	screen.CanIssue = true
	screen.RevokeAllURL = panelweb.MutationURL(r.Context(), h.tokenURL(r, "/revoke-all"))
	return nil
}

func safeListPersonalTokens[U auth.Authenticatable](r *web.Request, user *U) (tokens []auth.PersonalAccessToken, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			tokens, err = nil, fmt.Errorf("flint/apitokens: %v", rec)
		}
	}()
	return auth.Tokens[U](r, user)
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

func (h *personalHandler[U]) create(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, true); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
		}
		return web.Fail(err)
	}
	form, badJSON := panelweb.ReadJSON[createTokenInput](r)
	if badJSON != nil {
		return badJSON
	}
	if res := verifyLocalPassword(r, (*user).AuthPassword(), form.Current); res != nil {
		return res
	}
	name := strings.TrimSpace(form.Name)
	if name == "" || utf8.RuneCountInString(name) > maxTokenNameLength {
		return panelweb.ResponseError(r, http.StatusUnprocessableEntity, "Enter a token name between 1 and 80 characters.")
	}
	scopes, scopeMsg := h.validateScopes(form.Scopes, form.Wildcard)
	if scopeMsg != "" {
		return panelweb.ResponseError(r, http.StatusUnprocessableEntity, scopeMsg)
	}
	days, daysMsg := h.validateLifetime(form.Days)
	if daysMsg != "" {
		return panelweb.ResponseError(r, http.StatusUnprocessableEntity, daysMsg)
	}

	opts := []auth.TokenOption{auth.WithScopes(scopes...)}
	if days > 0 {
		opts = append(opts, auth.ExpiresIn(time.Duration(days)*24*time.Hour))
	}
	created, err := auth.CreateToken[U](r, user, name, opts...)
	if err != nil {
		if isTokensDisabledError(err) {
			return panelweb.ResponseError(r, http.StatusServiceUnavailable, tokensDisabledText)
		}
		return web.Fail(err)
	}

	h.recordAudit(r, "api_token.created", strconv.FormatInt(created.Token.ID, 10), map[string]any{
		metaKeyName: created.Token.Name,
		"scopes":    strings.Join(created.Token.Scopes, ","),
	})

	record := h.makeTokenView(r, created.Token, date.Now(r))
	return web.JSON(map[string]any{
		"ok":     true,
		"token":  created.PlainText(),
		"record": record,
	}).WithStatus(http.StatusCreated).
		WithHeader("Cache-Control", "private, no-store").
		WithHeader("Referrer-Policy", "no-referrer")
}

func (h *personalHandler[U]) revoke(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, false); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
		}
		return web.Fail(err)
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	}
	tok, err := auth.FindToken[U](r, user, id)
	if err != nil {
		if isTokensDisabledError(err) {
			return panelweb.ResponseError(r, http.StatusServiceUnavailable, tokensDisabledText)
		}
		return web.Fail(err)
	}
	if tok == nil {
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	}
	if err := tok.Revoke(r); err != nil {
		return web.Fail(err)
	}
	h.recordAudit(r, "api_token.revoked", strconv.FormatInt(tok.ID, 10), map[string]any{
		metaKeyName: tok.Name,
	})
	return web.JSON(map[string]any{"ok": true}).WithHeader("Cache-Control", "private, no-store")
}

func (h *personalHandler[U]) revokeAll(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, true); res != nil {
		return res
	}
	user, err := h.currentUser(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
		}
		return web.Fail(err)
	}
	form, badJSON := panelweb.ReadJSON[revokeAllInput](r)
	if badJSON != nil {
		return badJSON
	}
	if res := verifyLocalPassword(r, (*user).AuthPassword(), form.Current); res != nil {
		return res
	}
	revoked, err := auth.RevokeAllTokens[U](r, user)
	if err != nil {
		if isTokensDisabledError(err) {
			return panelweb.ResponseError(r, http.StatusServiceUnavailable, tokensDisabledText)
		}
		return web.Fail(err)
	}
	if revoked > 0 {
		h.recordAudit(r, "api_token.revoked_all", (*user).AuthIdentifier(), map[string]any{
			metaKeyRevoked: revoked,
		})
	}
	return web.JSON(map[string]any{"ok": true, metaKeyRevoked: revoked}).WithHeader("Cache-Control", "private, no-store")
}

func verifyLocalPassword(r *web.Request, storedHash, current string) *web.Response {
	if storedHash == "" {
		return panelweb.ResponseError(r, http.StatusUnprocessableEntity, localAccountRequiredText)
	}
	if err := auth.ConfirmPassword(r, current); err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
		}
		if _, ok := errors.AsType[*web.InputError](err); ok {
			return panelweb.ResponseError(r, http.StatusUnprocessableEntity, "The provided password is incorrect.")
		}
		return web.Fail(err)
	}
	return nil
}

func (h *personalHandler[U]) validateScopes(selected []string, wildcard bool) ([]string, string) {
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

func (h *personalHandler[U]) validateLifetime(daysPtr *int) (int, string) {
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

func (h *personalHandler[U]) recordAudit(r *web.Request, kind, recordID string, meta map[string]any) {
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
