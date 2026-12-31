package flint

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.laravel.com/config"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/internal/flinttest"
	inboxmod "github.com/gratiflow/flint-go/internal/modules/inbox"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/resource"
)

func TestInboxDeliveryRequiresAdmissionAndRecipientSource(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	msg := inbox.Message{Kind: "orders.shipped", IdempotencyKey: "order-7"}
	build := func(context.Context) (inbox.Text, error) {
		t.Fatal("prepared text before resolving an authorized recipient")
		return inbox.Text{}, nil
	}
	check := func(name string, got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Errorf("%s returned %v, want %v", name, got, want)
		}
	}

	webOnly := New(Config{}, adminauth.Module()).Inbox().WithText(build)
	check("queue", webOnly.Queue(ctx, msg), resource.ErrForbidden)
	check("queue role", webOnly.QueueRole(ctx, "sales", msg), resource.ErrForbidden)
	check("queue admins", webOnly.QueueAdmins(ctx, msg), resource.ErrForbidden)
	check("unregistered admin directory", webOnly.NotifyAdmins(ctx, msg), ErrPanelNotRegistered)

	host := New(Config{Authorize: func(context.Context, Principal) error { return nil }}).Inbox().WithText(build)
	check("no admin directory", host.NotifyAdmins(ctx, msg), ErrOperationUnavailable)
	check("no role directory", host.QueueRole(ctx, "sales", msg), ErrOperationUnavailable)
	check("no preferences", host.SetPreference(ctx, msg.Kind, inbox.Off), ErrOperationUnavailable)

	offline := New(Config{}, access.Module()).Inbox().WithText(build)
	check("access not started", offline.NotifyRole(ctx, "sales", msg), access.ErrUnavailable)
	check("queued role without access", offline.QueueRole(ctx, "sales", msg), access.ErrUnavailable)
	check("admins without access", offline.NotifyAdmins(ctx, msg), access.ErrUnavailable)
	check("queued admins without access", offline.QueueAdmins(ctx, msg), access.ErrUnavailable)
}

func TestInboxDeliveryBindsVerifiedRequestToPanelAndRecipient(t *testing.T) {
	t.Parallel()
	app := flinttest.New(t)
	user := Principal{Namespace: "staff", Subject: "alice"}
	ctx := WithPrincipal(app.Context(), user)
	p := New(Config{Authorize: func(context.Context, Principal) error { return resource.ErrForbidden }})
	host := p.inboxHost()
	_, bind := inboxmod.New()
	p.operations.Store(&panelOperations{app: config.From(ctx), prefix: "office_", inbox: bind(host)})
	msg := inbox.Message{Kind: "orders.shipped", IdempotencyKey: "order-7"}
	stop := errors.New("stop before delivery")
	calls := 0
	service := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		calls++
		if who, ok := PrincipalFrom(to); !ok || who != user || panelstore.Table(to, "inbox") != "office_inbox" {
			t.Fatalf("wrong delivery context for %v", who)
		}
		return inbox.Text{}, stop
	})
	verified := context.WithValue(ctx, verifiedPanelRequest{}, accessIdentity{p, user})
	if err := service.Notify(verified, msg); !errors.Is(err, stop) {
		t.Fatalf("verified delivery lost its request identity: %v", err)
	}
	other := WithPrincipal(verified, Principal{Namespace: "staff", Subject: "bob"})
	foreign := context.WithValue(ctx, verifiedPanelRequest{}, accessIdentity{new(Panel), user})
	for _, invalid := range []context.Context{other, foreign} {
		if err := service.Notify(invalid, msg); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("reused another recipient's or panel's admission: %v", err)
		}
	}
	for _, unavailable := range []struct {
		ops  *panelOperations
		want error
	}{
		{&panelOperations{app: config.Default(), prefix: "other_"}, ErrPanelNotRegistered},
		{&panelOperations{app: config.From(ctx), prefix: "office_"}, ErrOperationUnavailable},
	} {
		p.operations.Store(unavailable.ops)
		if prefix, err := host.Prefix(verified); !errors.Is(err, unavailable.want) || prefix != "" {
			t.Errorf("stale worker got prefix %q and error %v, want %v", prefix, err, unavailable.want)
		}
		if _, err := host.AuthorizeContext(verified); !errors.Is(err, unavailable.want) {
			t.Errorf("stale request returned %v, want %v", err, unavailable.want)
		}
	}
	if calls != 1 {
		t.Errorf("prepared text %d times, want one verified delivery", calls)
	}
	app.Notifications.AssertNothingSent()
}

func TestInboxDeliveryRejectsInvalidIndependentRecipients(t *testing.T) {
	t.Parallel()
	app := flinttest.New(t)
	ctx := app.Context()
	p := New(Config{Authorize: func(context.Context, Principal) error { return nil }}, adminauth.Module())
	_, bind := inboxmod.New()
	p.operations.Store(&panelOperations{app: config.From(ctx), inbox: bind(p.inboxHost())})
	service := p.Inbox().WithText(func(context.Context) (inbox.Text, error) {
		t.Fatal("prepared text for an invalid administrator")
		return inbox.Text{}, nil
	})
	for _, who := range []Principal{{Namespace: "staff", Subject: "72"}, {Namespace: panel.AdminNamespace, Subject: "bad-id"}} {
		err := service.Queue(WithPrincipal(ctx, who), inbox.Message{Kind: "orders.shipped", IdempotencyKey: "order-7"})
		if !errors.Is(err, resource.ErrForbidden) {
			t.Errorf("queued for %v: got %v, want forbidden", who, err)
		}
	}
	app.Notifications.AssertNothingSent()
}

type inboxDirectory struct{ owner, editor Principal }

func (d inboxDirectory) Load(ctx context.Context) (access.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return access.Snapshot{}, err
	}
	return access.Snapshot{
		Generation: 1, Members: []Principal{d.owner, d.editor}, Superusers: []Principal{d.owner},
		Roles:       []access.Role{{ID: "sales", Name: "Sales"}},
		Assignments: []access.Assignment{{Principal: d.editor, RoleID: "sales"}},
	}, nil
}

func TestInboxDeliveryUsesCurrentDirectoryForEachAudience(t *testing.T) {
	t.Parallel()
	ctx := flinttest.New(t).Context()
	d := inboxDirectory{Principal{Namespace: "staff", Subject: "owner"}, Principal{Namespace: "staff", Subject: "editor"}}
	p := New(Config{}, access.Module(access.Config{Source: d}))
	p.operations.Store(&panelOperations{app: config.From(ctx)})
	if err := p.Access().Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Access().Stop)
	if got, err := p.resolveAdminRecipients(ctx); err != nil || !slices.Equal(got, []Principal{d.editor, d.owner}) {
		t.Fatalf("admins must include the owner exactly once: %v, %v", got, err)
	}
	if got, err := p.resolveRoleRecipients(ctx, "sales", nil); err != nil || !slices.Equal(got, []Principal{d.editor}) {
		t.Fatalf("ownership alone must not grant a role subscription: %v, %v", got, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.resolveAdminRecipients(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("admin lookup ignored cancellation: %v", err)
	}
	if _, err := p.resolveRoleRecipients(canceled, "sales", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("role lookup ignored cancellation: %v", err)
	}
}
