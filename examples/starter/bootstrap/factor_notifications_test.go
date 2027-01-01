package bootstrap //nolint:testpackage // Exercise the starter's private listener registration.

import (
	"context"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/event"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/inbox"
)

func TestFactorNotificationsAfterCommit(t *testing.T) {
	t.Parallel()
	owner := flint.Principal{Namespace: "laravel", Subject: "17"}
	var calls int
	panel := flint.New(flint.Config{Authorize: func(ctx context.Context, p flint.Principal) error {
		calls++
		if p != owner || db.InTransaction(ctx) {
			t.Error("wrong recipient or uncommitted delivery")
		}
		return nil
	}}, inbox.Module())
	modules := []flint.Module{flint.TwoFactor[models.User](flint.TwoFactorConfig{}), inbox.Module()}
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{panel},
		Register: func(r *laravel.Registrar) error {
			// Only the composition with both modules may install listeners.
			registerFactorNotifications(r, panel, modules[:1])
			registerFactorNotifications(r, panel, modules[1:])
			registerFactorNotifications(r, panel, modules)
			return nil
		},
	}, laraveltest.Env(map[string]string{
		"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC),
		"DATABASE_URL": "sqlite::memory:", "FLINT_TABLE_PREFIX": "notice_",
	}))
	client.Command("migrate --force").AssertSuccessful()
	ctx := client.Context()
	u := models.User{ID: 17, Email: "owner@example.test", Password: "private", RememberToken: new("private")}
	enabled := auth.TwoFactorEnabled[models.User]{User: u}
	codes := auth.RecoveryCodesGenerated[models.User]{User: u}
	disabled := auth.TwoFactorDisabled[models.User]{User: u}
	rollback := errors.New("rollback")
	for _, test := range []struct {
		events []any
		result error
		want   int
	}{
		{[]any{enabled, codes, disabled}, rollback, 0},
		{[]any{enabled, codes}, nil, 1},
		{[]any{codes}, nil, 2},
		{[]any{disabled}, nil, 3},
	} {
		before := calls
		err := db.Transaction(ctx, func(tx context.Context) error {
			if err := db.Transaction(tx, func(nested context.Context) error {
				for _, e := range test.events {
					if err := event.Dispatch(nested, e); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			if calls != before {
				t.Fatal("delivered before outer commit")
			}
			return test.result
		})
		// Admission runs when resolving the recipient and again on delivery.
		// Count messages at the channel, and ensure rollback never reached it.
		if !errors.Is(err, test.result) || test.result != nil && calls != before {
			t.Fatalf("authorization calls %d, transaction error %v", calls-before, err)
		}
		checkFactorNotices(t, ctx, test.want)
	}
}

func checkFactorNotices(t *testing.T, ctx context.Context, want int) {
	t.Helper()
	type entry struct{ Kind, Title, Message, Destination, Reference string }
	rows, err := db.Table("notice_inbox").OrderBy("position_no").Get[entry](ctx)
	if err != nil || len(rows) != want {
		t.Fatalf("committed rows %d, want %d, error %v", len(rows), want, err)
	}
	for i, row := range rows {
		title := "New recovery codes generated"
		if i == 2 {
			title = "Two-factor authentication disabled"
		}
		if row.Kind != "security.factor" || row.Title != title ||
			row.Message != "Contact your administrator if you did not make this change." ||
			row.Destination != "" || row.Reference != "" {
			t.Fatal("unexpected factor notification content")
		}
	}
}
