package apitokens

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

type adminHandler struct {
	path, auditName string
	independent     bool
	cfg             ManagementConfig
	hooks           HostHooks
}

type adminTokenView struct {
	ID              string     `json:"id"`
	UserID          string     `json:"userId"`
	OwnerLabel      string     `json:"ownerLabel"`
	OwnerEmail      string     `json:"ownerEmail,omitempty"`
	Name            string     `json:"name"`
	Scopes          []string   `json:"scopes"`
	CreatedAt       time.Time  `json:"createdAt"`
	LastUsedAt      *time.Time `json:"lastUsedAt,omitempty"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	Status          string     `json:"status"`
	RevokeURL       string     `json:"revokeUrl,omitempty"`
	RevokeAllOwnerU string     `json:"revokeAllOwnerUrl,omitempty"`
}

type adminScreenView struct {
	AdminTokens     bool             `json:"adminTokens,omitempty"`
	SwitchURL       string           `json:"switchUrl,omitempty"`
	PersonalURL     string           `json:"personalUrl,omitempty"`
	URL             string           `json:"url"`
	Back            string           `json:"back"`
	BackLabel       string           `json:"backLabel"`
	Query           string           `json:"query"`
	Status          string           `json:"status"`
	UserID          string           `json:"userId"`
	Page            int              `json:"page"`
	Total           int64            `json:"total"`
	PreviousURL     string           `json:"previousUrl,omitempty"`
	NextURL         string           `json:"nextUrl,omitempty"`
	CanRevoke       bool             `json:"canRevoke"`
	CanPrune        bool             `json:"canPrune"`
	PruneURL        string           `json:"pruneUrl,omitempty"`
	PruneAfterHours int              `json:"pruneAfterHours"`
	Tokens          []adminTokenView `json:"tokens"`
}

func (h *adminHandler) canAction(ctx context.Context, action Action) bool {
	if h.hooks.HasAccess {
		perm := h.permissionForAction(action)
		if perm == "" || h.hooks.Can == nil || !h.hooks.Can(ctx, perm) {
			return false
		}
	}
	if h.cfg.Authorize != nil {
		return h.cfg.Authorize(ctx, action) == nil
	}
	return h.hooks.HasAccess
}

func (h *adminHandler) permissionForAction(action Action) string {
	if h.independent {
		switch action {
		case ActionView:
			return AdminView
		case ActionRevoke:
			return AdminRevoke
		case ActionPrune:
			return AdminPrune
		default:
			return ""
		}
	}
	switch action {
	case ActionView:
		return View
	case ActionRevoke:
		return Revoke
	case ActionPrune:
		return Prune
	default:
		return ""
	}
}

func (h *adminHandler) authorizeSetting(r *web.Request) error {
	if !h.canAction(r.Context(), ActionView) {
		return resource.ErrForbidden
	}
	return nil
}

func (h *adminHandler) authorizeView(r *web.Request) error {
	if h.cfg.Authorize != nil {
		if err := h.cfg.Authorize(r.Context(), ActionView); err != nil {
			return err
		}
	}
	if !h.hooks.HasAccess && h.cfg.Authorize == nil {
		return resource.ErrForbidden
	}
	return nil
}

func (h *adminHandler) authorizeRevoke(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	if h.cfg.Authorize != nil {
		if err := h.cfg.Authorize(r.Context(), ActionRevoke); err != nil {
			return err
		}
	}
	if !h.hooks.HasAccess && h.cfg.Authorize == nil {
		return resource.ErrForbidden
	}
	return nil
}

func (h *adminHandler) authorizePrune(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) {
		return resource.ErrForbidden
	}
	if h.cfg.Authorize != nil {
		if err := h.cfg.Authorize(r.Context(), ActionPrune); err != nil {
			return err
		}
	}
	if !h.hooks.HasAccess && h.cfg.Authorize == nil {
		return resource.ErrForbidden
	}
	return nil
}

func (h *adminHandler) adminURL(r *web.Request, suffix string) string {
	return panelweb.URL(panelweb.BasePath(r.Context()), h.path+suffix)
}

func buildFilterURL(base, q, status, userID string, page int) string {
	values := url.Values{}
	if q != "" {
		values.Set("q", q)
	}
	if status != "" && status != statusAll {
		values.Set("status", status)
	}
	if userID != "" {
		values.Set("user_id", userID)
	}
	if page > 1 {
		values.Set("page", strconv.Itoa(page))
	}
	if len(values) == 0 {
		return base
	}
	return base + "?" + values.Encode()
}

func (h *adminHandler) list(r *web.Request) *web.Response {
	query := r.URL.Query()
	term := strings.TrimSpace(query.Get("q"))
	status := normalizeStatus(query.Get("status"))
	userID := strings.TrimSpace(query.Get("user_id"))
	page, _ := strconv.Atoi(query.Get("page"))
	if page < 1 {
		page = 1
	}

	now := date.Now(r)
	filter := ListFilter{
		Query:           term,
		MatchedOwnerIDs: h.searchOwners(r, term),
		Status:          status,
		UserID:          userID,
		Page:            page,
	}
	result, owners, err := h.listPage(r, now, filter)
	if err != nil {
		return web.Fail(err)
	}
	if result.Page > 1 && len(result.Rows) == 0 && result.Total > 0 {
		lastPage := int((result.Total + defaultPageSize - 1) / defaultPageSize)
		filter.Page = lastPage
		result, owners, err = h.listPage(r, now, filter)
		if err != nil {
			return web.Fail(err)
		}
	}

	canMutate := accesscheck.AllowsMutation(r.Context())
	canRevoke := canMutate && h.canAction(r.Context(), ActionRevoke)
	canPrune := canMutate && h.canAction(r.Context(), ActionPrune)

	baseURL := h.adminURL(r, "")
	back, backLabel := panelweb.SettingsReturn(r)
	screen := adminScreenView{
		AdminTokens:     h.independent,
		URL:             baseURL,
		Back:            back,
		BackLabel:       backLabel,
		Query:           term,
		Status:          status,
		UserID:          userID,
		Page:            result.Page,
		Total:           result.Total,
		CanRevoke:       canRevoke,
		CanPrune:        canPrune,
		PruneAfterHours: h.cfg.PruneAfterHours,
		Tokens:          make([]adminTokenView, 0, len(result.Rows)),
	}
	if canPrune {
		screen.PruneURL = panelweb.MutationURL(r.Context(), h.adminURL(r, "/prune"))
	}
	if result.Page > 1 {
		screen.PreviousURL = buildFilterURL(baseURL, term, status, userID, result.Page-1)
	}
	if result.HasNext {
		screen.NextURL = buildFilterURL(baseURL, term, status, userID, result.Page+1)
	}

	revocable, err := h.pageRevocations(r.Context(), canRevoke, owners)
	if err != nil {
		return web.Fail(err)
	}
	for _, row := range result.Rows {
		rowStatus := statusActive
		if row.ExpiresAt != nil && !row.ExpiresAt.After(now) {
			rowStatus = statusExpired
		}
		idStr := strconv.FormatInt(row.ID, 10)
		ownerLabel := "#" + row.UserID
		ownerEmail := ""
		if resolved, ok := owners[row.UserID]; ok {
			if strings.TrimSpace(resolved.Label) != "" {
				ownerLabel = resolved.Label
			}
			ownerEmail = resolved.Email
		}
		scopes := row.Scopes.V
		if scopes == nil {
			scopes = []string{}
		}
		item := adminTokenView{
			ID:         idStr,
			UserID:     row.UserID,
			OwnerLabel: ownerLabel,
			OwnerEmail: ownerEmail,
			Name:       row.Name,
			Scopes:     scopes,
			CreatedAt:  row.CreatedAt,
			LastUsedAt: row.LastUsedAt,
			ExpiresAt:  row.ExpiresAt,
			Status:     rowStatus,
		}
		if canRevoke && (!h.independent || revocable[row.UserID]) {
			item.RevokeURL = panelweb.MutationURL(r.Context(), h.adminURL(r, "/"+idStr+"/revoke"))
			item.RevokeAllOwnerU = panelweb.MutationURL(
				r.Context(), h.adminURL(r, "/owners/"+url.PathEscape(row.UserID)+"/revoke-all"),
			)
		}
		screen.Tokens = append(screen.Tokens, item)
	}

	items, _ := panelweb.RequestSettings(r)
	screen.links(items, canMutate)
	return inertia.Render(AdminPage, inertia.Props{
		"apiTokensAdmin":           screen,
		panelweb.SettingsItemsProp: items,
	}).WithHeader("Cache-Control", "private, no-store")
}

func (h *adminHandler) searchOwners(r *web.Request, term string) []string {
	if term == "" || h.cfg.SearchOwners == nil {
		return nil
	}
	ids, err := h.cfg.SearchOwners(r.Context(), term)
	if err != nil {
		r.Report(err)
		return nil
	}
	return ids
}

func (s *adminScreenView) links(items []panelweb.SettingItem, canMutate bool) {
	for _, item := range items {
		switch {
		case item.ID == PersonalDestination && canMutate:
			s.PersonalURL = item.URL
		case item.ID == AdminDestination && s.AdminTokens, item.ID == independentDestination && !s.AdminTokens:
			s.SwitchURL = item.URL
		}
	}
}

func (h *adminHandler) resolveOwnersBatch(r *web.Request, rows []TokenRow) map[string]Owner {
	if h.cfg.ResolveOwners == nil || len(rows) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.UserID != "" && !seen[row.UserID] {
			seen[row.UserID] = true
			ids = append(ids, row.UserID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	owners, err := h.cfg.ResolveOwners(r.Context(), ids)
	if err != nil {
		r.Report(err)
		return nil
	}
	return owners
}

func (h *adminHandler) revoke(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, false); res != nil {
		return res
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || h.independent && r.PathValue("id") != strconv.FormatInt(id, 10) {
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	}
	meta, deleted, err := h.deleteToken(r.Context(), id)
	if errors.Is(err, resource.ErrForbidden) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if err != nil {
		return web.Fail(err)
	}
	if !deleted {
		return panelweb.ResponseError(r, http.StatusNotFound, "Token not found.")
	}
	recordTokenAudit(r, h.hooks.Journal, h.auditName, "api_token.admin_revoked", strconv.FormatInt(meta.ID, 10), map[string]any{
		"owner_id":  meta.UserID,
		metaKeyName: meta.Name,
	})
	return web.JSON(map[string]any{"ok": true}).WithHeader("Cache-Control", "private, no-store")
}

func (h *adminHandler) revokeAllForOwner(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, false); res != nil {
		return res
	}
	userID := strings.TrimSpace(r.PathValue("userId"))
	if userID == "" {
		return panelweb.ResponseError(r, http.StatusBadRequest, "Owner ID is required.")
	}
	if h.independent {
		if _, valid := canonicalAdminID(r.PathValue("userId")); !valid {
			return panelweb.ResponseError(r, http.StatusBadRequest, "Invalid owner ID.")
		}
	}
	revoked, err := h.deleteOwnerTokens(r.Context(), userID)
	if errors.Is(err, resource.ErrForbidden) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if err != nil {
		return web.Fail(err)
	}
	if revoked > 0 {
		recordTokenAudit(r, h.hooks.Journal, h.auditName, "api_token.admin_revoked_owner", userID, map[string]any{
			metaKeyRevoked: revoked,
		})
	}
	return web.JSON(map[string]any{"ok": true, metaKeyRevoked: revoked}).WithHeader("Cache-Control", "private, no-store")
}

func (h *adminHandler) prune(r *web.Request) *web.Response {
	if !accesscheck.AllowsMutation(r.Context()) {
		return panelweb.ResponseError(r, http.StatusForbidden, "Access denied.")
	}
	if res := requireJSONPost(r, false); res != nil {
		return res
	}
	before := date.Now(r).Add(-time.Duration(h.cfg.PruneAfterHours) * time.Hour)
	pruned, err := h.pruneTokens(r.Context(), before)
	if err != nil {
		return web.Fail(err)
	}
	if pruned > 0 {
		recordTokenAudit(r, h.hooks.Journal, h.auditName, "api_token.admin_pruned", "expired", map[string]any{
			"pruned":      pruned,
			"after_hours": h.cfg.PruneAfterHours,
		})
	}
	return web.JSON(map[string]any{"ok": true, "pruned": pruned}).WithHeader("Cache-Control", "private, no-store")
}
