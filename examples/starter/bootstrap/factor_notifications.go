package bootstrap

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/inbox"
)

// Confirmation also emits TwoFactorEnabled. Listen only for the generated
// codes and disablement. Extract the ID immediately so a deferred listener
// never retains the event's full user (including credentials).
func registerFactorNotifications(registrar *laravel.Registrar, panel *flint.Panel, modules []flint.Module) {
	if !slices.ContainsFunc(modules, func(m flint.Module) bool { return m.ID == "flint.two-factor" }) ||
		!slices.ContainsFunc(modules, func(m flint.Module) bool { return m.ID == "flint.inbox" }) {
		return
	}
	afterChange := func(ctx context.Context, id int64, disabled bool) error {
		return db.AfterCommit(ctx, func(committed context.Context) error {
			owner := flint.Principal{Namespace: "laravel", Subject: strconv.FormatInt(id, 10)}
			delivery := panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
				return factorNotice(flint.ActionLocale(to), disabled), nil
			})
			err := delivery.Notify(flint.WithPrincipal(context.WithoutCancel(committed), owner), inbox.Message{
				IdempotencyKey: "factor." + rand.Text(), Kind: "security.factor",
			})
			if err != nil {
				return errors.New("starter: could not deliver the factor change notification")
			}
			return nil
		})
	}
	registrar.Listeners(
		laravel.ListenAtDispatch(func(ctx context.Context, e auth.RecoveryCodesGenerated[models.User]) error {
			return afterChange(ctx, e.User.ID, false)
		}),
		laravel.ListenAtDispatch(func(ctx context.Context, e auth.TwoFactorDisabled[models.User]) error {
			return afterChange(ctx, e.User.ID, true)
		}),
	)
}

func factorNotice(language string, disabled bool) inbox.Text {
	if language == "ru" {
		title := "Созданы новые резервные коды"
		if disabled {
			title = "Двухфакторная аутентификация отключена"
		}
		return inbox.Text{Title: title, Message: "Если вы этого не делали, обратитесь к администратору."}
	}
	title := "New recovery codes generated"
	if disabled {
		title = "Two-factor authentication disabled"
	}
	return inbox.Text{Title: title, Message: "Contact your administrator if you did not make this change."}
}
