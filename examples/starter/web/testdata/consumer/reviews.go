package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"example.test/flint-consumer/database/seeders"
	"example.test/flint-consumer/models"
	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/resource"
)

// Review is an ordinary host model. Its team ID never reaches the browser.
type Review struct {
	ID         int64
	TeamID     int64
	AuthorID   int64
	Author     *ReviewAuthor `model:"belongs_to,foreign_key=author_id"`
	Title      string
	Body       string
	Published  bool
	Attachment string
}

// ReviewAuthor is the author profile visible within one team.
type ReviewAuthor struct {
	ID     int64
	TeamID int64
	Name   string
	Handle string
}

const (
	reviewsDestination = "reviews"
	reviewPublished    = "published"
)

func createReviews(ctx context.Context) error {
	if err := schema.Create(ctx, "review_authors", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("team_id")
		table.String("name")
		table.String("handle")
	}); err != nil {
		return err
	}
	return schema.Create(ctx, "reviews", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("team_id")
		table.BigInteger("author_id")
		table.String("title")
		table.Text("body")
		table.Boolean(reviewPublished)
		table.Text("attachment")
	})
}

func seedReviews(ctx context.Context) error {
	for _, sample := range []struct {
		author ReviewAuthor
		review Review
	}{
		{ReviewAuthor{TeamID: 1, Name: "Alex Rivera", Handle: "@alexrivera"}, Review{
			Title: "A quiet workspace", Body: "Light, spacious, and quiet even at lunchtime.",
			Attachment: "Day pass for desk 14, 11:30–14:00.\n",
		}},
		{ReviewAuthor{TeamID: 1, Name: "Nina Park", Handle: "@ninapark"}, Review{
			Title: "Great coffee", Body: "The single origin espresso was my favorite.",
		}},
		{ReviewAuthor{TeamID: 2, Name: "Sam Lee", Handle: "@samlee"}, Review{
			Title: "Private team review", Body: "Another team's submission.", Attachment: "Private team pass.\n",
		}},
	} {
		if err := model.Create(ctx, &sample.author); err != nil {
			return err
		}
		sample.review.TeamID, sample.review.AuthorID = sample.author.TeamID, sample.author.ID
		if err := model.Create(ctx, &sample.review); err != nil {
			return err
		}
	}
	return nil
}

func canModerate(r *web.Request) error {
	user := auth.User[models.User](r)
	if user == nil || user.Email != seeders.DemoEmail {
		return resource.ErrForbidden
	}
	return nil
}

func teamReviews(ctx context.Context) *model.Builder[Review] {
	team := auth.User[models.User](ctx).TeamID
	return model.Query[Review]().WhereEq("team_id", team).
		WithRequiredWhere("author", func(authors *model.Builder[ReviewAuthor]) *model.Builder[ReviewAuthor] {
			return authors.WhereEq("team_id", team)
		})
}

func reviewBadge(r *web.Request, destination string) flint.NavigationBadge {
	if destination != reviewsDestination || canModerate(r) != nil {
		return flint.NavigationBadge{}
	}
	pending, err := teamReviews(r).WhereEq(reviewPublished, false).Count(r)
	if err != nil {
		return flint.NavigationBadge{}
	}
	return flint.NavigationBadge{Count: pending, Tone: "primary"}
}

type reviewView struct {
	Author       string `json:"author"`
	AuthorHandle string `json:"authorHandle"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	Published    bool   `json:"published"`
	URL          string `json:"url"`
	FileURL      string `json:"fileUrl,omitempty"`
	ApproveURL   string `json:"approveUrl,omitempty"`
}

func reviewURL(r *web.Request, row Review) string {
	return flint.PanelURL(r, "/reviews/"+strconv.FormatInt(row.ID, 10))
}

func reviewsPage() flint.Module {
	return flint.PageWith(flint.PageOptions{
		ID: reviewsDestination, Path: "/reviews", Title: "Reviews", Titles: map[string]string{"ru": "Отзывы"},
		Component: "Reviews/Index", Authorize: canModerate,
		// Both routes inherit canModerate and resolve the current team's row again.
		API: []flint.Route{
			{Method: http.MethodGet, Path: "/reviews/{id}/file", Handler: reviewFile},
			{Method: http.MethodPost, Path: "/reviews/{id}/approve", Handler: approveReview},
		},
	}, loadReviews)
}

func loadReviews(r *web.Request) ([]reviewView, error) {
	rows, err := teamReviews(r).OrderBy("id").Get(r)
	if err != nil {
		return nil, err
	}
	views := make([]reviewView, 0, len(rows))
	for _, row := range rows {
		if row.Author == nil {
			continue
		}
		view := reviewView{
			Author: row.Author.Name, AuthorHandle: row.Author.Handle, Title: row.Title,
			Body: row.Body, Published: row.Published, URL: reviewURL(r, row),
		}
		if row.Attachment != "" {
			view.FileURL = view.URL + "/file"
		}
		if !row.Published {
			view.ApproveURL = flint.PanelMutationURL(r, "/reviews/"+strconv.FormatInt(row.ID, 10)+"/approve")
		}
		views = append(views, view)
	}
	return views, nil
}

func findReview(r *web.Request, ref string) (Review, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id <= 0 {
		return Review{}, resource.ErrNotFound
	}
	row, err := teamReviews(r).WhereEq("id", id).First(r)
	if db.IsNotFound(err) || (err == nil && row.Author == nil) {
		return Review{}, resource.ErrNotFound
	}
	return row, err
}

// This host keeps each small text attachment on the review itself.
func reviewFile(r *web.Request) *web.Response {
	row, err := findReview(r, r.PathValue("id"))
	if errors.Is(err, resource.ErrNotFound) || (err == nil && row.Attachment == "") {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}
	return web.StreamDownload("visit-pass.txt", func(w io.Writer) error {
		_, err := io.WriteString(w, row.Attachment)
		return err
	}).WithHeader("Cache-Control", "private, no-store")
}

func reviewDetailPage() flint.Module {
	return flint.Page(flint.PageOptions{
		ID: "reviews.detail", Parent: reviewsDestination, Hidden: true, Path: "/reviews/{id}",
		Title: "Review details", Component: "Reviews/Show", Authorize: canModerate,
		Load: func(r *web.Request) (any, error) {
			row, err := findReview(r, r.PathValue("id"))
			if err != nil {
				return nil, err
			}
			return map[string]any{"title": row.Title, "author": row.Author.Name, "body": row.Body, "published": row.Published}, nil
		},
	})
}

// Recheck access and the record's scope whenever a notification is displayed.
func reviewLink(r *web.Request, destination, reference string) string {
	if destination != reviewsDestination || canModerate(r) != nil {
		return ""
	}
	row, err := findReview(r, reference)
	if err != nil {
		return ""
	}
	return reviewURL(r, row)
}

var errReviewChanged = errors.New("review is no longer pending")

func approveReview(r *web.Request) *web.Response {
	row, err := findReview(r, r.PathValue("id"))
	if errors.Is(err, resource.ErrNotFound) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}
	id := strconv.FormatInt(row.ID, 10)
	// The change and the personal notice share the host's connection.
	err = db.Transaction(r.Context(), func(tx context.Context) error {
		n, err := teamReviews(tx).WhereEq("id", row.ID).WhereEq(reviewPublished, false).Update(tx, db.Values{reviewPublished: true})
		if err != nil {
			return err
		}
		if n == 0 {
			return errReviewChanged
		}
		return flint.From(tx).Inbox().Notify(tx, inbox.Message{
			IdempotencyKey: "review.published." + id, Kind: "review.published",
			Title: "Published · " + row.Title, Message: "The review is now visible to readers.",
			Destination: reviewsDestination, Reference: id,
		})
	})
	if errors.Is(err, errReviewChanged) {
		return web.Abort(http.StatusConflict)
	}
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]bool{"published": true})
}
