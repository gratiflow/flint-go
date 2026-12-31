package main

import (
	"context"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/inbox"
)

func TestConsumerLocalizedInbox(t *testing.T) {
	t.Parallel()
	// Synthetic AuthHub identities belong to the same ЦОП review team.
	reviewer := func(subject string) flint.Principal {
		return flint.Principal{Namespace: "authhub", Subject: subject}
	}
	anna, ben, manager := reviewer("anna"), reviewer("ben"), reviewer("manager")
	source := consumerAccessSource{state: access.Snapshot{
		Generation: 1, Members: []flint.Principal{anna, ben, manager},
		Roles:       []access.Role{{ID: "reviewers", Name: "Reviewers", Permissions: []string{"requests.review"}}},
		Assignments: []access.Assignment{{Principal: anna, RoleID: "reviewers"}, {Principal: ben, RoleID: "reviewers"}},
	}}
	panel := flint.New(flint.Config{
		ClientFS: consumerClientFS(flint.React),
		ResolvePrincipal: func(r *web.Request) (flint.Principal, bool, error) {
			account := r.Header.Get("X-Test-Account")
			return reviewer(account), account != "", nil
		},
	}, access.Module(access.Config{Headless: true, Source: source, Permissions: []string{"requests.review"}}),
		flint.Locale(flint.LocaleOptions{Messages: map[string]map[string]string{
			"ru": {"Notifications": "Уведомления ЦОП"},
		}}), inbox.Module())
	translations, err := fs.Sub(fstest.MapFS{
		"lang/ru.json": &fstest.MapFile{Data: []byte(`{
            "Request received": "Заявка получена",
            "Review request #:id.": "Проверьте заявку № :id."
        }`)},
	}, "lang")
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "DATABASE_URL": "sqlite::memory:",
		}),
		Packages: []laravel.Package{panel}, Drivers: []db.Driver{sqlite.Driver}, Translations: translations,
	})
	client.Command("migrate --force").AssertSuccessful()
	if err := panel.Access().Start(client.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(panel.Access().Stop)
	ctx, cancel := context.WithTimeout(client.Context(), 3*time.Second)
	defer cancel()
	if err := panel.Access().WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	russian := client.WithHeader("X-Test-Account", anna.Subject)
	russian.PostJSON("/admin/locale", map[string]string{"locale": "ru"}).AssertOK().AssertJSONPath("locale", "ru")
	russian.Get("/admin/notifications").AssertOK().AssertInertia("Flint/Notifications").
		AssertProp("localeMessages.Notifications", "Уведомления ЦОП")

	var recipients []flint.Principal
	delivery := panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		who, _ := flint.PrincipalFrom(to)
		recipients = append(recipients, who)
		if err := panel.Access().Check(to, "requests.review"); err != nil {
			return inbox.Text{}, err
		}
		return inbox.Text{
			Title:   lang.Get(to, "Request received"),
			Message: lang.Get(to, "Review request #:id.", "id", "1024"),
		}, nil
	})
	sender := flint.WithPrincipal(lang.WithLocale(client.Context(), "en"), manager)
	if err := delivery.NotifyRole(sender, "reviewers", inbox.Message{
		IdempotencyKey: "request-1024", Kind: "request.created",
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(recipients, []flint.Principal{anna, ben}) {
		t.Fatalf("recipients: %v", recipients)
	}
	const items = "/admin/notifications/items"
	russian.GetJSON(items).AssertOK().AssertJSONPath("unread", 1).
		AssertJSONPath("items.0.title", "Заявка получена").AssertJSONPath("items.0.message", "Проверьте заявку № 1024.")
	client.WithHeader("X-Test-Account", ben.Subject).GetJSON(items).AssertOK().AssertJSONPath("unread", 1).
		AssertJSONPath("items.0.title", "Request received").AssertJSONPath("items.0.message", "Review request #1024.")
	client.WithHeader("X-Test-Account", manager.Subject).GetJSON(items).AssertOK().AssertJSONPath("unread", 0)

	// The existing API keeps literal text even when the recipient has a translation.
	if err := panel.Inbox().Notify(flint.WithPrincipal(sender, anna), inbox.Message{
		IdempotencyKey: "literal", Kind: "request.created", Title: "Request received", Message: "Unchanged",
	}); err != nil {
		t.Fatal(err)
	}
	russian.GetJSON(items).AssertOK().AssertJSONPath("unread", 2).
		AssertJSONPath("items.0.title", "Request received").AssertJSONPath("items.0.message", "Unchanged")
}
