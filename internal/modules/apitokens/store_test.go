package apitokens_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/internal/modules/apitokens"
)

func ownerTokens(t *testing.T, queries *[]string, ownerType string, ids ...string) context.Context {
	t.Helper()
	ctx := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		QueryListener: func(_ context.Context, q db.ExecutedQuery) {
			*queries = append(*queries, q.SQL)
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	if _, err := db.Exec(ctx, `CREATE TABLE owner_tokens (
		id INTEGER PRIMARY KEY, user_id `+ownerType+`, name TEXT, scopes TEXT,
		created_at TIMESTAMP, last_used_at TIMESTAMP, expires_at TIMESTAMP
	)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, id := range ids {
		if err := db.Table("owner_tokens").Insert(ctx, db.Values{
			"id": i + 1, "user_id": id, "name": "reader", "scopes": "[]", "created_at": now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	*queries = nil
	return ctx
}

func TestListTokensBatchesMatchedOwnerIDs(t *testing.T) {
	t.Parallel()
	const quoted = "O'Brien?"
	var queries []string
	ctx := ownerTokens(t, &queries, "TEXT", "13", "013", "13x", quoted, "staff", "item-196", "outside")
	now := time.Now().UTC()
	filter := apitokens.ListFilter{Query: "unmatched", MatchedOwnerIDs: []string{"13", quoted, " staff ", quoted, ""}}
	page, err := apitokens.ListTokens(ctx, "owner_tokens", now, filter)
	if err != nil || page.Total != 3 || len(page.Rows) != 3 || page.Rows[0].UserID != "staff" ||
		page.Rows[1].UserID != quoted || page.Rows[2].UserID != "13" {
		t.Fatalf("mixed owner search: %+v, %v", page, err)
	}
	if len(queries) != 2 {
		t.Fatalf("expected count and page queries, got %v", queries)
	}
	for _, query := range queries {
		if !strings.Contains(query, "CAST(user_id AS TEXT) IN (?, ?, ?)") ||
			strings.Count(strings.ToLower(query), " in (") != 1 || strings.Contains(query, quoted) {
			t.Fatalf("expected a single bound list of owner IDs: %s", query)
		}
	}
	// Only the first 200 distinct non-empty owner IDs may join the search.
	for i := range 197 {
		filter.MatchedOwnerIDs = append(filter.MatchedOwnerIDs, "item-"+strconv.Itoa(i))
	}
	filter.MatchedOwnerIDs = append(filter.MatchedOwnerIDs, "outside")
	if page, err := apitokens.ListTokens(ctx, "owner_tokens", now, filter); err != nil || page.Total != 4 ||
		len(page.Rows) != 4 || page.Rows[0].UserID != "item-196" {
		t.Fatalf("owner search limit: %+v, %v", page, err)
	}
	filter.MatchedOwnerIDs = []string{"13"}
	if page, err := apitokens.ListTokens(ctx, "owner_tokens", now, filter); err != nil || page.Total != 1 ||
		len(page.Rows) != 1 || page.Rows[0].UserID != "13" {
		t.Fatalf("numeric owners only: %+v, %v", page, err)
	}
}

func TestTextTokenOwnerFilterAndRevoke(t *testing.T) {
	t.Parallel()
	var queries []string
	ctx := ownerTokens(t, &queries, "TEXT", "13", "13", "013", "13x", "9223372036854775807", "9223372036854775808")
	checkOwnerAndRevoke(t, ctx, "13", 2)
	checkOwnerAndRevoke(t, ctx, "013", 1)
	checkOwnerAndRevoke(t, ctx, "13x", 1)
	checkOwnerAndRevoke(t, ctx, "9223372036854775807", 1)
	checkOwnerAndRevoke(t, ctx, "9223372036854775808", 1)
}

func TestNumericTokenOwnerFilterAndRevoke(t *testing.T) {
	t.Parallel()
	var queries []string
	ctx := ownerTokens(t, &queries, "BIGINT", "13", "9223372036854775806", "9223372036854775807")
	filter := apitokens.ListFilter{Query: "unmatched", MatchedOwnerIDs: []string{"013", "13x", "9223372036854775807"}}
	page, err := apitokens.ListTokens(ctx, "owner_tokens", time.Now(), filter)
	if err != nil || page.Total != 1 || len(page.Rows) != 1 || page.Rows[0].UserID != "9223372036854775807" {
		t.Fatalf("numeric owner search: %+v, %v", page, err)
	}
	checkOwnerAndRevoke(t, ctx, "013", 0)
	checkOwnerAndRevoke(t, ctx, "13x", 0)
	checkOwnerAndRevoke(t, ctx, "9223372036854775808", 0)
	checkOwnerAndRevoke(t, ctx, "9223372036854775807", 1)
	checkOwnerAndRevoke(t, ctx, "9223372036854775806", 1)
	queries = nil
	checkOwnerAndRevoke(t, ctx, "13", 1)
	for _, query := range queries {
		if !strings.Contains(query, `"user_id" = ?`) {
			t.Fatalf("expected direct user_id comparison: %s", query)
		}
	}
}

func checkOwnerAndRevoke(t *testing.T, ctx context.Context, id string, count int64) {
	t.Helper()
	filter := apitokens.ListFilter{UserID: " " + id + " "}
	page, err := apitokens.ListTokens(ctx, "owner_tokens", time.Now(), filter)
	if err != nil || page.Total != count || int64(len(page.Rows)) != count {
		t.Fatalf("filter owner %q: %+v, %v", id, page, err)
	}
	for _, row := range page.Rows {
		if row.UserID != id {
			t.Fatalf("filter owner %q returned %q", id, row.UserID)
		}
	}
	if n, err := apitokens.RevokeAllForOwner(ctx, "owner_tokens", filter.UserID); err != nil || n != count {
		t.Fatalf("revoke owner %q: %d, %v", id, n, err)
	}
	if n, err := apitokens.RevokeAllForOwner(ctx, "owner_tokens", id); err != nil || n != 0 {
		t.Fatalf("repeat revoke owner %q: %d, %v", id, n, err)
	}
}
