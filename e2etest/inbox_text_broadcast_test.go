package e2etest_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/lang"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

func TestInboxWithTextBroadcast(t *testing.T) {
	t.Parallel()
	p, c := broadcastInbox(t, inbox.Options{})
	ctx := lang.WithLocale(flint.WithPrincipal(c.Context(), flint.Principal{Namespace: "host", Subject: "owner"}), "en")
	setInboxLanguage(c, "bob", "ru")
	var calls []string
	var event string
	service := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		who, ok := flint.PrincipalFrom(to)
		if !ok || who.Namespace != "host" {
			t.Fatalf("unexpected recipient: %+v", who)
		}
		calls = append(calls, who.Subject)
		return inbox.Text{Title: event + " " + who.Subject, Message: flint.ActionLocale(to) + "/" + lang.Locale(to)}, nil
	})
	expectCalls := func(want ...string) {
		t.Helper()
		if !slices.Equal(calls, want) {
			t.Fatalf("%s recipients: %v, want %v", event, calls, want)
		}
		calls = nil
	}
	event = "scoped"
	long := strings.Repeat("x", 255)
	msg := inbox.Message{IdempotencyKey: long, Kind: "orders.shipped"}
	if err := service.NotifyRole(ctx, "editors", msg, access.ScopeRef{Kind: "team", ID: "1"}); err != nil {
		t.Fatal(err)
	}
	expectCalls("alice")
	// A personal retry using the established long-key format must deduplicate.
	alice := flint.Principal{Namespace: "host", Subject: "alice"}
	msg.IdempotencyKey = panel.OperationHash(long, panel.OperationHash(panel.PreferenceKey(alice)))
	msg.Title, msg.Message = "scoped alice", "en/en"
	if err := p.Inbox().Notify(flint.WithPrincipal(ctx, alice), msg); err != nil {
		t.Fatal(err)
	}
	assertConnectionCount(t, ctx, "bcast_inbox", 1)

	event = "role"
	if err := service.QueueRole(ctx, "editors", inboxMessage("role"), access.ScopeRef{Kind: "team", ID: "2"}); err != nil {
		t.Fatal(err)
	}
	expectCalls("alice", "bob")
	event = "admins"
	if err := service.NotifyAdmins(ctx, inboxMessage("admins")); err != nil {
		t.Fatal(err)
	}
	expectCalls("alice", "bob", "owner")
	event = "queued"
	if err := service.QueueAdmins(ctx, inboxMessage("queued")); err != nil {
		t.Fatal(err)
	}
	expectCalls("alice", "bob", "owner")
	assertConnectionCount(t, ctx, "jobs", 5)
	assertConnectionCount(t, ctx, "bcast_inbox", 4)
	setInboxLanguage(c, "bob", "en")
	setInboxLanguage(c, "alice", "ru")
	// Removing an assignment does not revoke admission or rebuild the audience.
	snapshot, err := p.Access().Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Access().Change(ctx, access.Change{
		ExpectedGeneration: snapshot.Generation, Operation: access.RevokeRole,
		Assignment: access.Assignment{
			Principal: flint.Principal{Namespace: "host", Subject: "bob"},
			RoleID:    "editors", Scope: access.ScopeRef{Kind: "team", ID: "2"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	c.Command("queue:work --stop-when-empty").AssertSuccessful()
	expectCalls()
	assertConnectionCount(t, ctx, "jobs", 0)
	assertConnectionCount(t, ctx, "bcast_inbox", 9)
	assertInboxText(t, c, "alice",
		inbox.Text{Title: "queued alice", Message: "en/en"}, inbox.Text{Title: "role alice", Message: "en/en"},
		inbox.Text{Title: "admins alice", Message: "en/en"}, inbox.Text{Title: "scoped alice", Message: "en/en"})
	assertInboxText(t, c, "bob",
		inbox.Text{Title: "queued bob", Message: "ru/ru"}, inbox.Text{Title: "role bob", Message: "ru/ru"},
		inbox.Text{Title: "admins bob", Message: "ru/ru"})
	assertInboxText(t, c, "owner",
		inbox.Text{Title: "queued owner", Message: "en/en"}, inbox.Text{Title: "admins owner", Message: "en/en"})
}

type inboxBuildError struct{}

func (inboxBuildError) Error() string { return "private diagnostic" }
func (inboxBuildError) Unwrap() error { return resource.ErrForbidden }

func TestInboxWithTextPartialBroadcast(t *testing.T) {
	t.Parallel()
	p, c := broadcastInbox(t, inbox.Options{})
	ctx := c.Context()
	custom := errors.New("private account detail")
	service := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		who, _ := flint.PrincipalFrom(to)
		switch who.Subject {
		case "alice":
			return inbox.Text{Title: "Alice"}, nil
		case "bob":
			return inbox.Text{}, inboxBuildError{}
		case "owner":
			return inbox.Text{}, custom
		default:
			t.Fatalf("unexpected recipient: %v", who)
			return inbox.Text{}, nil
		}
	})
	for i, send := range []func(context.Context, inbox.Message) error{service.NotifyAdmins, service.QueueAdmins} {
		err := send(ctx, inboxMessage([]string{"direct", "queued"}[i]))
		var failure inboxBuildError
		if !errors.As(err, &failure) || !errors.Is(err, resource.ErrForbidden) ||
			!errors.Is(err, custom) || strings.Contains(err.Error(), "private") {
			t.Fatalf("lost or exposed preparation errors: %v", err)
		}
	}
	assertConnectionCount(t, ctx, "jobs", 1)
	assertConnectionCount(t, ctx, "bcast_inbox", 1)
	c.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertInboxText(t, c, "alice", inbox.Text{Title: "Alice"}, inbox.Text{Title: "Alice"})
	assertInboxText(t, c, "bob")
	assertInboxText(t, c, "owner")

	invalid := service.WithText(func(to context.Context) (inbox.Text, error) {
		who, _ := flint.PrincipalFrom(to)
		if who.Subject == "alice" {
			return inbox.Text{}, nil
		}
		return inbox.Text{Title: "continued"}, nil
	})
	if err := invalid.NotifyRole(ctx, "editors", inboxMessage("partial")); err == nil {
		t.Fatal("discarded text validation error")
	}
	assertInboxText(t, c, "bob", inbox.Text{Title: "continued"})
	assertConnectionCount(t, ctx, "bcast_inbox", 3)
}

func TestInboxWithTextBroadcastValidationAndCancellation(t *testing.T) {
	t.Parallel()
	p, c := broadcastInbox(t, inbox.Options{})
	ctx, cancel := context.WithCancel(c.Context())
	defer cancel()
	calls := 0
	service := p.Inbox().WithText(func(context.Context) (inbox.Text, error) {
		calls++
		cancel()
		return inbox.Text{Title: "cancelled"}, nil
	})
	for _, msg := range []inbox.Message{
		{Kind: "valid"},
		{Kind: "valid", IdempotencyKey: strings.Repeat("k", 256)},
		{Kind: "bad kind", IdempotencyKey: "event"},
		{Kind: "valid", IdempotencyKey: "event", Destination: "invalid path"},
		{Kind: "valid", IdempotencyKey: "event", Reference: "no destination"},
	} {
		if service.NotifyRole(ctx, "empty", msg) == nil || service.QueueRole(ctx, "editors", msg) == nil ||
			service.Notify(ctx, msg) == nil {
			t.Fatal("accepted invalid event metadata")
		}
	}
	if err := service.QueueRole(ctx, "empty", inbox.Message{Kind: "valid", IdempotencyKey: "event"}); err != nil || calls != 0 {
		t.Fatalf("empty role: calls=%d, err=%v", calls, err)
	}
	if err := service.QueueRole(ctx, "editors", inboxMessage("cancel")); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("broadcast cancellation: calls=%d, err=%v", calls, err)
	}
	assertConnectionCount(t, c.Context(), "jobs", 0)
	assertConnectionCount(t, c.Context(), "bcast_inbox", 0)
}

func TestInboxWithTextBroadcastLocaleReadFailure(t *testing.T) {
	t.Parallel()
	p, c := broadcastInbox(t, inbox.Options{})
	ctx := c.Context()
	// SQLite accepts a non-numeric revision. Only the affected recipient's
	// preference read fails when Laravel scans it into the revision counter.
	alice := flint.Principal{Namespace: "host", Subject: "alice"}
	if err := db.Table("bcast_user_locale").Insert(ctx, db.Values{
		"user_key": panel.PreferenceKey(alice), "locale": "ru", "revision": "invalid",
	}); err != nil {
		t.Fatal(err)
	}
	var recipients []string
	delivery := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		who, _ := flint.PrincipalFrom(to)
		recipients = append(recipients, who.Subject)
		return inbox.Text{Title: "Ready for " + who.Subject}, nil
	})
	if err := delivery.QueueRole(ctx, "editors", inboxMessage("partial")); err == nil {
		t.Fatal("locale read failure lost during broadcast")
	}
	if !slices.Equal(recipients, []string{"bob"}) {
		t.Fatalf("built text for %v, want only bob", recipients)
	}
	assertConnectionCount(t, ctx, "jobs", 1)
	c.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertInboxText(t, c, "bob", inbox.Text{Title: "Ready for bob"})
	assertConnectionCount(t, ctx, "bcast_inbox", 1)
}
