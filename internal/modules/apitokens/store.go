package apitokens

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
)

const (
	// DefaultTable is Laravel Go's default personal access tokens table.
	DefaultTable = "personal_access_tokens"

	statusAll     = "all"
	statusActive  = "active"
	statusExpired = "expired"

	defaultPageSize     = 20
	maxPageSize         = 100
	maxPageNumber       = 100000
	maxSearchedOwnerIDs = 200
)

var safeTablePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// ValidateTable validates a personal access tokens table identifier fail-closed.
func ValidateTable(table string) error {
	if table == "" {
		return nil
	}
	if len(table) > 64 || !safeTablePattern.MatchString(table) {
		return fmt.Errorf("flint/apitokens: invalid table name %q", table)
	}
	return nil
}

func resolveTable(table string) string {
	if table == "" {
		return DefaultTable
	}
	return table
}

// TokenRow holds non-secret metadata scanned from personal_access_tokens.
// The hashed token column is intentionally never selected.
type TokenRow struct {
	ID         int64             `db:"id"`
	UserID     string            `db:"user_id"`
	Name       string            `db:"name"`
	Scopes     db.JSON[[]string] `db:"scopes"`
	CreatedAt  time.Time         `db:"created_at"`
	LastUsedAt *time.Time        `db:"last_used_at"`
	ExpiresAt  *time.Time        `db:"expires_at"`
}

// TokenMeta summarizes one token for audit logging without secrets.
type TokenMeta struct {
	ID     int64
	UserID string
	Name   string
}

// ListFilter narrows admin token inspection queries.
type ListFilter struct {
	Query           string
	MatchedOwnerIDs []string
	Status          string
	UserID          string
	Page            int
	PageSize        int
}

// ListPage holds one page of non-secret token metadata.
type ListPage struct {
	Rows    []TokenRow
	Total   int64
	Page    int
	HasNext bool
}

func normalizeStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case statusActive:
		return statusActive
	case statusExpired:
		return statusExpired
	default:
		return statusAll
	}
}

func normalizePage(page, size int) (resolvedPage, resolvedSize int) {
	if page < 1 {
		page = 1
	}
	if page > maxPageNumber {
		page = maxPageNumber
	}
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	return page, size
}

func userIDCastExpr(ctx context.Context) string {
	if db.From(ctx).Dialect() == db.MySQL {
		return "CAST(user_id AS CHAR)"
	}
	return "CAST(user_id AS TEXT)"
}

func parsePositiveDecimalID(raw string) (int64, bool) {
	if raw == "" {
		return 0, false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func whereUserID(ctx context.Context, q *db.Query, userID string) *db.Query {
	if id, ok := parsePositiveDecimalID(userID); ok {
		return q.WhereEq("user_id", id)
	}
	return q.WhereRaw(userIDCastExpr(ctx)+" = ?", userID)
}

func applyAdminFilter(ctx context.Context, q *db.Query, filter ListFilter, now time.Time) *db.Query {
	if userID := strings.TrimSpace(filter.UserID); userID != "" {
		q = whereUserID(ctx, q, userID)
	}
	switch normalizeStatus(filter.Status) {
	case statusActive:
		q = q.WhereGroup(func(g *db.Query) *db.Query {
			return g.WhereNull("expires_at").OrWhere("expires_at", ">", now)
		})
	case statusExpired:
		q = q.WhereNotNull("expires_at").Where("expires_at", "<=", now)
	}
	if term := strings.TrimSpace(filter.Query); term != "" {
		pattern := "%" + escapeLike(strings.ToLower(term)) + "%"
		castExpr := userIDCastExpr(ctx)
		numIDs, strIDs := splitOwnerIDs(filter.MatchedOwnerIDs)
		q = q.WhereGroup(func(g *db.Query) *db.Query {
			g = g.WhereRaw("LOWER(name) LIKE ? ESCAPE '!'", pattern).
				OrWhereRaw("LOWER("+castExpr+") LIKE ? ESCAPE '!'", pattern)
			if len(numIDs) > 0 {
				g = g.OrWhereGroup(func(sub *db.Query) *db.Query {
					return sub.WhereIn("user_id", numIDs)
				})
			}
			for _, sid := range strIDs {
				g = g.OrWhereRaw(castExpr+" = ?", sid)
			}
			return g
		})
	}
	return q
}

func splitOwnerIDs(rawIDs []string) (numeric []any, text []string) {
	if len(rawIDs) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(rawIDs))
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if len(seen) > maxSearchedOwnerIDs {
			break
		}
		if n, ok := parsePositiveDecimalID(id); ok {
			numeric = append(numeric, n)
		} else {
			text = append(text, id)
		}
	}
	return numeric, text
}

func escapeLike(s string) string {
	replacer := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return replacer.Replace(s)
}

// ListTokens returns paginated metadata from the personal_access_tokens table.
func ListTokens(ctx context.Context, table string, now time.Time, filter ListFilter) (ListPage, error) {
	tbl := resolveTable(table)
	page, size := normalizePage(filter.Page, filter.PageSize)

	base := applyAdminFilter(ctx, db.Table(tbl), filter, now)
	total, err := base.Count(db.Writer(ctx))
	if err != nil {
		return ListPage{}, err
	}

	rows, err := applyAdminFilter(ctx, db.Table(tbl), filter, now).
		Select("id", "user_id", "name", "scopes", "created_at", "last_used_at", "expires_at").
		OrderByDesc("id").
		Limit(size + 1).
		Offset((page - 1) * size).
		Get[TokenRow](db.Writer(ctx))
	if err != nil {
		return ListPage{}, err
	}

	hasNext := len(rows) > size
	if hasNext {
		rows = rows[:size]
	}
	return ListPage{Rows: rows, Total: int64(total), Page: page, HasNext: hasNext}, nil
}

// RevokeTokenByID deletes one token by primary key and returns its metadata if found.
func RevokeTokenByID(ctx context.Context, table string, id int64) (TokenMeta, bool, error) {
	tbl := resolveTable(table)
	row, err := db.Table(tbl).
		Select("id", "user_id", "name").
		WhereEq("id", id).
		First[TokenMeta](db.Writer(ctx))
	if errors.Is(err, sql.ErrNoRows) {
		return TokenMeta{}, false, nil
	}
	if err != nil {
		return TokenMeta{}, false, err
	}
	deleted, err := db.Table(tbl).WhereEq("id", id).Delete(ctx)
	if err != nil {
		return TokenMeta{}, false, err
	}
	return row, deleted > 0, nil
}

// RevokeAllForOwner deletes every token owned by userID and returns the deleted count.
func RevokeAllForOwner(ctx context.Context, table, userID string) (int64, error) {
	tbl := resolveTable(table)
	return whereUserID(ctx, db.Table(tbl), strings.TrimSpace(userID)).Delete(ctx)
}

// PruneExpired deletes tokens whose expires_at is strictly before cutoff,
// matching Laravel Go's auth:prune-tokens command.
func PruneExpired(ctx context.Context, table string, before time.Time) (int64, error) {
	tbl := resolveTable(table)
	return db.Table(tbl).WhereNotNull("expires_at").WhereLt("expires_at", before).Delete(ctx)
}
