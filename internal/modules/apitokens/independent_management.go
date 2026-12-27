package apitokens

import (
	"context"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelstore"
)

// Source selection is fixed by the registered route, never an HTTP parameter.
func (h *adminHandler) listPage(r *web.Request, now time.Time, f ListFilter) (ListPage, map[string]Owner, error) {
	if h.independent {
		return listAdminTokens(r.Context(), now, f)
	}
	page, err := ListTokens(r.Context(), h.cfg.Table, now, f)
	if err != nil {
		return ListPage{}, nil, err
	}
	return page, h.resolveOwnersBatch(r, page.Rows), nil
}

func listAdminTokens(ctx context.Context, now time.Time, f ListFilter) (ListPage, map[string]Owner, error) {
	page, size := normalizePage(f.Page, f.PageSize)
	q := db.Table(panelstore.Table(ctx, adminTokenTable)+" as t").
		Join(panelstore.Table(ctx, panelstore.AdminAccounts)+" as a", "a.id", "=", "t.account_id").
		WhereNull("a.deleted_at").WhereColumn("a.security_version", "=", "t.security_version")
	if f.UserID != "" {
		id, valid := parsePositiveDecimalID(f.UserID)
		if !valid {
			return ListPage{Page: page}, nil, nil
		}
		q = q.WhereEq("t.account_id", id)
	}
	switch normalizeStatus(f.Status) {
	case statusActive:
		q = q.WhereGt("t.expires_at", now.Unix())
	case statusExpired:
		q = q.WhereLe("t.expires_at", now.Unix())
	}
	if f.Query != "" {
		search := "%" + escapeLike(strings.ToLower(f.Query)) + "%"
		q = q.WhereGroup(func(g *db.Query) *db.Query {
			g = g.WhereRaw("LOWER(t.name) LIKE ? ESCAPE '!'", search).
				OrWhereRaw("LOWER(a.email) LIKE ? ESCAPE '!'", search).
				OrWhereRaw("LOWER(a.display_name) LIKE ? ESCAPE '!'", search)
			if id, valid := parsePositiveDecimalID(f.Query); valid {
				g = g.OrWhere("t.account_id", "=", id)
			}
			return g
		})
	}
	total, err := q.Count(db.Writer(ctx))
	if err != nil {
		return ListPage{}, nil, err
	}
	type listingRow struct {
		ID, AccountID, CreatedAt, ExpiresAt int64
		LastUsedAt                          *int64
		Email, DisplayName, Name            string
		Scopes                              db.JSON[[]string]
	}
	rows, err := q.Select("t.id", "t.account_id", "t.name", "t.scopes", "t.created_at", "t.last_used_at", "t.expires_at",
		"a.email", "a.display_name").OrderByDesc("t.id").Limit(size).Offset((page - 1) * size).Get[listingRow](db.Writer(ctx))
	if err != nil {
		return ListPage{}, nil, err
	}
	out := ListPage{Page: page, Total: int64(total), HasNext: page*size < total, Rows: make([]TokenRow, len(rows))}
	owners := make(map[string]Owner, len(rows))
	for i, row := range rows {
		meta := adminTokenRow{CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, LastUsedAt: row.LastUsedAt}.metadata()
		id := strconv.FormatInt(row.AccountID, 10)
		out.Rows[i] = TokenRow{
			ID: row.ID, UserID: id, Name: row.Name, Scopes: row.Scopes,
			CreatedAt: meta.CreatedAt, LastUsedAt: meta.LastUsedAt, ExpiresAt: meta.ExpiresAt,
		}
		owners[id] = Owner{ID: id, Label: row.DisplayName, Email: row.Email}
	}
	return out, owners, nil
}

func (h *adminHandler) deleteToken(ctx context.Context, id int64) (TokenMeta, bool, error) {
	if !h.independent {
		return RevokeTokenByID(ctx, h.cfg.Table, id)
	}
	row, err := adminTokens(ctx).Select(accountColumn, metaKeyName).WhereEq("id", id).First[adminTokenRow](ctx)
	if db.IsNotFound(err) {
		return TokenMeta{}, false, nil
	}
	if err != nil {
		return TokenMeta{}, false, err
	}
	count, err := adminTokens(ctx).WhereEq("id", id).Delete(ctx)
	return TokenMeta{ID: id, UserID: strconv.FormatInt(row.AccountID, 10), Name: row.Name}, count > 0, err
}

func (h *adminHandler) deleteOwnerTokens(ctx context.Context, userID string) (int64, error) {
	if !h.independent {
		return RevokeAllForOwner(ctx, h.cfg.Table, userID)
	}
	accountID, valid := parsePositiveDecimalID(userID)
	if !valid {
		return 0, nil
	}
	return adminTokens(ctx).WhereEq(accountColumn, accountID).Delete(ctx)
}

func (h *adminHandler) pruneTokens(ctx context.Context, before time.Time) (int64, error) {
	if !h.independent {
		return PruneExpired(ctx, h.cfg.Table, before)
	}
	return adminTokens(ctx).WhereLt(expiryColumn, before.Unix()).Delete(ctx)
}
