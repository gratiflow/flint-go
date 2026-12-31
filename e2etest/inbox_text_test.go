package e2etest_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/resource"
)

func setInboxLanguage(c *laraveltest.Client, subject, language string) {
	c.WithHeader("X-Test-Account", subject).PostJSON("/office/locale", map[string]string{"locale": language}).
		AssertOK().AssertJSONPath("locale", language)
}

func assertInboxText(t *testing.T, c *laraveltest.Client, subject string, want ...inbox.Text) {
	t.Helper()
	got := c.WithHeader("X-Test-Account", subject).GetJSON(itemsURL).AssertOK().JSON[inboxPageResult]()
	if len(got.Items) != len(want) || got.Unread != len(want) {
		t.Fatalf("inbox for %s: %d items, %d unread, want %d", subject, len(got.Items), got.Unread, len(want))
	}
	for i, expected := range want {
		item := got.Items[i]
		if item.Title != expected.Title || item.Message != expected.Message {
			t.Fatalf("inbox for %s, item %d: got %.60q / %.60q, want %.60q / %.60q",
				subject, i, item.Title, item.Message, expected.Title, expected.Message)
		}
	}
}

func TestInboxWithTextRecipientLocale(t *testing.T) {
	t.Parallel()
	f := inboxApp(t, "sqlite::memory:", inbox.Module(), flint.Locale(flint.LocaleOptions{
		Default: "de",
		Supported: []flint.LocaleSpec{
			{Code: "de", Label: "Deutsch"}, {Code: "ru", Label: "Русский"}, {Code: "pt-BR", Label: "Português"},
		},
	}))
	ctx := lang.WithLocale(f.actor(), "en")
	var calls int
	service := f.panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		calls++
		if principal, ok := flint.PrincipalFrom(to); !ok || principal != (flint.Principal{Namespace: "host", Subject: "one"}) {
			t.Fatalf("unexpected recipient %+v", principal)
		}
		return inbox.Text{Title: flint.ActionLocale(to), Message: lang.Locale(to)}, nil
	})
	send := func(key string) {
		t.Helper()
		msg := inboxMessage(key)
		msg.Title, msg.Message = "", "discarded\x00"
		if err := service.Notify(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	send("missing")
	setInboxLanguage(f.client, "one", "ru")
	send("ru")
	setInboxLanguage(f.client, "one", "pt-BR")
	send("regional")
	if _, err := db.Table("team_user_locale").Update(ctx, db.Values{"locale": "removed"}); err != nil {
		t.Fatal(err)
	}
	send("removed")
	assertInboxText(t, f.client, "one", inbox.Text{Title: "de", Message: "de"}, inbox.Text{Title: "pt-BR", Message: "pt-BR"},
		inbox.Text{Title: "ru", Message: "ru"}, inbox.Text{Title: "de", Message: "de"})
	if calls != 4 || lang.Locale(ctx) != "en" {
		t.Fatalf("calls=%d, caller locale=%q", calls, lang.Locale(ctx))
	}
}

func TestInboxWithTextAdmissionAndStorage(t *testing.T) {
	t.Parallel()
	scope := &reportTenant{}
	f := inboxApp(t, "sqlite::memory:", inbox.Module(inbox.Options{Scope: scope}), flint.Locale())
	ctx := f.actor()
	execConnectionFixture(t, ctx, "DROP TABLE team_user_locale")
	plain := f.panel.Inbox()
	service := plain.WithText(func(context.Context) (inbox.Text, error) {
		t.Fatal("built text without admission or readable locale")
		return inbox.Text{}, nil
	})
	for _, send := range []func(context.Context, inbox.Message) error{service.Notify, service.Queue} {
		scope.current = ""
		if err := send(ctx, inboxMessage("scope")); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("missing partition: %v", err)
		}
		scope.current = "north"
		stale := context.WithValue(ctx, tenantContextKey{}, "south")
		if err := send(stale, inboxMessage("revoked")); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("revoked partition: %v", err)
		}
		denied := flint.WithPrincipal(ctx, flint.Principal{Namespace: "host", Subject: "disabled"})
		if err := send(denied, inboxMessage("denied")); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("denied account: %v", err)
		}
		if err := send(ctx, inboxMessage("unavailable")); err == nil || errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("missing locale storage: %v", err)
		}
	}
	assertConnectionCount(t, ctx, "team_inbox", 0)
	assertConnectionCount(t, ctx, "jobs", 0)
	if err := plain.Notify(ctx, inboxMessage("plain")); err != nil {
		t.Fatal(err)
	}
	if err := service.WithText(nil).Queue(ctx, inboxMessage("plain-queued")); err != nil {
		t.Fatal(err)
	}
	f.client.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertConnectionCount(t, ctx, "team_inbox", 2)
}

func TestInboxWithTextCopiesAndRetries(t *testing.T) {
	t.Parallel()
	f := inboxApp(t, "sqlite::memory:", inbox.Module())
	ctx := lang.WithLocale(f.actor(), "ru")
	base := f.panel.Inbox()
	first := base.WithText(func(to context.Context) (inbox.Text, error) {
		if lang.Locale(to) != "en" || flint.ActionLocale(to) != "en" {
			t.Error("a disabled Locale module must use English")
		}
		return inbox.Text{Title: "first"}, base.Notify(to, inboxMessage("nested"))
	})
	second := first.WithText(func(context.Context) (inbox.Text, error) {
		return inbox.Text{Title: "second"}, nil
	})
	var group sync.WaitGroup
	for i, service := range []inbox.Service{first, second, first.WithText(nil), base} {
		group.Go(func() {
			if err := service.Notify(ctx, inboxMessage(strconv.Itoa(i))); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	rows, err := db.Table("team_inbox").OrderBy("reference").Get[struct{ Reference, Title, Message string }](ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("unexpected deliveries: %+v", rows)
	}
	for i, want := range []string{"first", "second", "Review 2", "Review 3", "Review nested"} {
		if rows[i].Title != want || i < 2 && rows[i].Message != "" || i >= 2 && rows[i].Message != "<b>plain text</b>" {
			t.Fatalf("delivery %d: %+v", i, rows[i])
		}
	}
	if err := first.Notify(ctx, inboxMessage("0")); err != nil {
		t.Fatal(err)
	}
	if err := second.Notify(ctx, inboxMessage("0")); !errors.Is(err, inbox.ErrConflict) {
		t.Fatalf("changed text for the same key: %v", err)
	}
	assertConnectionCount(t, ctx, "team_inbox", 5)
}

func TestInboxWithTextValidation(t *testing.T) {
	t.Parallel()
	f := inboxApp(t, "sqlite::memory:", inbox.Module())
	ctx := f.actor()
	sized := func(n int) string { return strings.Repeat("я", n/2) + strings.Repeat("a", n%2) }
	var built inbox.Text
	service := f.panel.Inbox().WithText(func(context.Context) (inbox.Text, error) { return built, nil })
	for i, text := range []inbox.Text{
		{Title: ""},
		{Title: "  "},
		{Title: "a\x00"},
		{Title: "\xff"},
		{Title: "ok", Message: "a\x00"},
		{Title: "ok", Message: "\xff"},
		{Title: sized(256)},
		{Title: "ok", Message: sized(16385)},
	} {
		built = text
		for _, send := range []func(context.Context, inbox.Message) error{service.Notify, service.Queue} {
			if err := send(ctx, inboxMessage(strconv.Itoa(i))); err == nil {
				t.Fatalf("accepted invalid text case %d", i)
			}
		}
	}
	assertConnectionCount(t, ctx, "team_inbox", 0)
	assertConnectionCount(t, ctx, "jobs", 0)
	for _, n := range []int{254, 255} {
		built = inbox.Text{Title: sized(n), Message: sized(16384 - 255 + n)}
		if err := service.Queue(ctx, inboxMessage(strconv.Itoa(n))); err != nil {
			t.Fatal(err)
		}
	}
	f.client.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertInboxText(t, f.client, "one", built, inbox.Text{Title: sized(254), Message: sized(16383)})
}

func TestInboxWithTextCancellation(t *testing.T) {
	t.Parallel()
	f := inboxApp(t, "sqlite::memory:", inbox.Module())
	for _, queued := range []bool{false, true} {
		ctx, cancel := context.WithCancel(f.actor())
		calls := 0
		service := f.panel.Inbox().WithText(func(context.Context) (inbox.Text, error) {
			calls++
			cancel()
			return inbox.Text{Title: "cancelled"}, nil
		})
		send := service.Notify
		if queued {
			send = service.Queue
		}
		for range 2 {
			if err := send(ctx, inboxMessage("cancel")); !errors.Is(err, context.Canceled) {
				cancel()
				t.Fatalf("cancelled: %v", err)
			}
		}
		cancel()
		if calls != 1 {
			t.Fatalf("built text %d times", calls)
		}
	}
	assertConnectionCount(t, f.actor(), "team_inbox", 0)
	assertConnectionCount(t, f.actor(), "jobs", 0)
}

func assertInboxPreviewDenied(t *testing.T, ctx context.Context, panel *flint.Panel) {
	t.Helper()
	localized := panel.Inbox().WithText(func(context.Context) (inbox.Text, error) {
		t.Error("prepared inbox text during role preview")
		return inbox.Text{Title: "Unexpected"}, nil
	})
	if !errors.Is(localized.Notify(ctx, inboxMessage("preview")), resource.ErrForbidden) ||
		!errors.Is(localized.Queue(ctx, inboxMessage("preview")), resource.ErrForbidden) {
		t.Error("personalized delivery bypassed role preview")
	}
}
