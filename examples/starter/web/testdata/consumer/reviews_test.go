package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"example.test/flint-consumer/database/seeders"
	"example.test/flint-consumer/models"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/resource"
)

func TestConsumerReviewAccess(t *testing.T) {
	t.Parallel()
	want := map[string]bool{
		"GET /reviews": true, "GET /reviews/{id}": true,
		"GET /reviews/{id}/file": true, "POST /reviews/{id}/approve": true,
	}
	for _, route := range slices.Concat(reviewsPage().Routes, reviewDetailPage().Routes) {
		key := route.Method + " " + route.Path
		if !want[key] || route.Authorize == nil {
			t.Fatalf("unexpected or unguarded route %s", key)
		}
		delete(want, key)
		r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), route.Method, route.Path, nil))
		user := &models.User{ID: 1, TeamID: 1, Email: seeders.DemoEmail}
		if err := route.Authorize(r.WithContext(auth.WithUser(t.Context(), user))); err != nil {
			t.Fatalf("moderator denied %s: %v", key, err)
		}
		user.Email = "editor@example.test"
		if err := route.Authorize(r.WithContext(auth.WithUser(t.Context(), user))); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("editor access to %s = %v, want forbidden", key, err)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing routes: %v", want)
	}
}

// Exercise the actual relationship query with inconsistent team assignments.
func TestConsumerTeamReviewScope(t *testing.T) {
	t.Parallel()
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := auth.WithUser(conn.Context(t.Context()), &models.User{ID: 1, Email: seeders.DemoEmail, TeamID: 1})
	if err := createReviews(ctx); err != nil {
		t.Fatal(err)
	}
	if err := seedReviews(ctx); err != nil {
		t.Fatal(err)
	}
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/reviews", nil)).WithContext(ctx)
	rows, err := loadReviews(r)
	if err != nil || len(rows) != 2 || rows[0].AuthorHandle != "@alexrivera" || rows[0].FileURL != "/admin/reviews/1/file" ||
		rows[0].ApproveURL != "/admin/reviews/1/approve" || rows[1].FileURL != "" {
		t.Fatalf("initial reviews = %+v, %v", rows, err)
	}
	// A foreign review pointing at our author and our review pointing at a
	// foreign author must both disappear from every destination.
	if _, err := db.Exec(ctx, "UPDATE reviews SET author_id = CASE id WHEN 1 THEN 3 ELSE 1 END WHERE id IN (1, 3)"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "3"} {
		if _, err := findReview(r, id); !errors.Is(err, resource.ErrNotFound) || reviewLink(r, "reviews", id) != "" {
			t.Fatalf("review %s reachable after author swap, lookup error = %v", id, err)
		}
	}
	if got := reviewBadge(r, "reviews").Count; got != 1 {
		t.Fatalf("pending count = %d, want 1", got)
	}
	n, err := teamReviews(r).WhereEq("published", false).Update(ctx, db.Values{"published": true})
	if err != nil || n != 1 {
		t.Fatalf("updated %d rows, want 1, %v", n, err)
	}
	rows, err = loadReviews(r)
	if err != nil || len(rows) != 1 || rows[0].AuthorHandle != "@ninapark" || !rows[0].Published || rows[0].ApproveURL != "" {
		t.Fatalf("published reviews = %+v, %v", rows, err)
	}
}
