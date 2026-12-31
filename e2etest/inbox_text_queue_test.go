package e2etest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/inbox"
)

type inboxPartitions map[string]string

func (s inboxPartitions) Current(_ context.Context, who flint.Principal) (string, error) {
	return s[who.Subject], nil
}

func (s inboxPartitions) Restore(ctx context.Context, _ flint.Principal, partition string) (context.Context, error) {
	// Restore can succeed even though Current now resolves to a different tenant.
	return context.WithValue(ctx, tenantContextKey{}, partition), nil
}

func TestInboxWithTextRestoresRecipientPartition(t *testing.T) {
	t.Parallel()
	scope := inboxPartitions{"alice": "north", "bob": "west", "owner": "south"}
	p, c := broadcastInbox(t, inbox.Options{Scope: scope})
	ctx := flint.WithPrincipal(c.Context(), flint.Principal{Namespace: "host", Subject: "owner"})
	ctx = context.WithValue(ctx, tenantContextKey{}, "south")
	service := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		who, _ := flint.PrincipalFrom(to)
		tenant, _ := to.Value(tenantContextKey{}).(string)
		if tenant != scope[who.Subject] {
			t.Errorf("%s sees %q, want %q", who.Subject, tenant, scope[who.Subject])
		}
		return inbox.Text{Title: tenant}, nil
	})
	if err := service.NotifyRole(ctx, "editors", inboxMessage("direct")); err != nil {
		t.Fatal(err)
	}
	if err := service.QueueRole(ctx, "editors", inboxMessage("queued")); err != nil {
		t.Fatal(err)
	}
	c.Command("queue:work --stop-when-empty").AssertSuccessful()
	for _, name := range []string{"alice", "bob"} {
		want := inbox.Text{Title: scope[name]}
		assertInboxText(t, c, name, want, want)
	}
}

func TestInboxWithTextNestedRequestPartition(t *testing.T) {
	t.Parallel()
	scope := inboxPartitions{"owner": "south", "alice": "north"}
	var f inboxFixture
	route := flint.Route{Method: http.MethodPost, Path: "/nested", Handler: func(r *web.Request) *web.Response {
		owner, _ := flint.PrincipalFrom(r.Context())
		ctx := context.WithValue(r.Context(), tenantContextKey{}, "south")
		reply := f.panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
			tenant, _ := to.Value(tenantContextKey{}).(string)
			return inbox.Text{Title: tenant}, nil
		})
		send := f.panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
			tenant, _ := to.Value(tenantContextKey{}).(string)
			return inbox.Text{Title: tenant}, reply.Queue(flint.WithPrincipal(to, owner), inboxMessage("reply"))
		})
		alice := flint.Principal{Namespace: "host", Subject: "alice"}
		if err := send.Notify(flint.WithPrincipal(ctx, alice), inboxMessage("nested")); err != nil {
			return web.Fail(err)
		}
		return web.JSON(map[string]bool{"ok": true})
	}}
	f = inboxApp(t, "sqlite::memory:", inbox.Module(inbox.Options{Scope: scope}),
		flint.Module{ID: "host.nested", Routes: []flint.Route{route}})
	f.client.WithHeader("X-Test-Account", "owner").PostJSON("/office/nested", nil).AssertOK()
	f.client.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertInboxText(t, f.client, "alice", inbox.Text{Title: "north"})
	assertInboxText(t, f.client, "owner", inbox.Text{Title: "south"})
}

func TestInboxWithTextQueuedRevocation(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"partition", "admission"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			scope := inboxPartitions{"alice": "north", "bob": "north", "owner": "north"}
			p, c := broadcastInbox(t, inbox.Options{Scope: scope})
			ctx := flint.WithPrincipal(c.Context(), flint.Principal{Namespace: "host", Subject: "owner"})
			calls := 0
			service := p.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
				calls++
				who, _ := flint.PrincipalFrom(to)
				return inbox.Text{Title: "north / " + who.Subject}, nil
			})
			if err := service.QueueRole(ctx, "editors", inboxMessage("private")); err != nil {
				t.Fatal(err)
			}
			assertConnectionCount(t, ctx, "jobs", 2)
			if reason == "partition" {
				scope["bob"] = "south"
			} else {
				snapshot, err := p.Access().Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = p.Access().Change(ctx, access.Change{
					ExpectedGeneration: snapshot.Generation, Operation: access.RemoveMember,
					Principal: flint.Principal{Namespace: "host", Subject: "bob"},
				}); err != nil {
					t.Fatal(err)
				}
			}
			c.Command("queue:work --stop-when-empty").AssertSuccessful()
			assertInboxText(t, c, "alice", inbox.Text{Title: "north / alice"})
			if reason == "partition" {
				assertInboxText(t, c, "bob")
				scope["bob"] = "north"
				assertInboxText(t, c, "bob")
			}
			assertConnectionCount(t, ctx, "bcast_inbox", 1)
			assertConnectionCount(t, ctx, "jobs", 1)
			if calls != 2 {
				t.Fatalf("worker rebuilt text: %d calls", calls)
			}
		})
	}
}

func TestInboxWithTextQueueCompatibility(t *testing.T) {
	t.Parallel()
	p := flint.New(flint.Config{Authorize: func(context.Context, flint.Principal) error { return nil }},
		inbox.Module(inbox.Options{Connection: "database", Queue: "office", Scope: &reportTenant{current: "north"}}))
	app := appearanceAppOptions(t, p, "office_")
	// Laravel forces all dispatches to the default connection in testing.
	// A local app with a sync default proves that Inbox selects the database.
	app.Env = app.Env.With(map[string]string{"APP_ENV": "local", "QUEUE_CONNECTION": "sync", "DATABASE_URL": "sqlite::memory:"})
	app.Migrations = []db.Migration{{Name: "2026_12_01_000000_queue", Run: queue.CreateTables}}
	c := laraveltest.New(t, app)
	c.Command("migrate --force").AssertSuccessful()
	ctx := flint.WithPrincipal(lang.WithLocale(c.Context(), "ru"), flint.Principal{Namespace: "host", Subject: "one"})
	calls := 0
	service := p.Inbox().WithText(func(context.Context) (inbox.Text, error) {
		calls++
		return inbox.Text{Title: "Ready", Message: "Stored"}, nil
	})
	if err := service.Queue(ctx, inboxMessage("new")); err != nil {
		t.Fatal(err)
	}
	assertConnectionCount(t, ctx, "office_inbox", 0)
	row, err := db.Table("jobs").WhereEq("queue", "office").First[struct{ Payload string }](ctx)
	if err != nil {
		t.Fatal(err)
	}
	var job struct {
		Job  string `json:"job"`
		Data struct {
			Channel string `json:"channel"`
			Message string `json:"message"`
		} `json:"data"`
		Locale string `json:"locale"`
	}
	if err := json.Unmarshal([]byte(row.Payload), &job); err != nil {
		t.Fatal(err)
	}
	if job.Job != "laravel.notification.deliver" || job.Data.Channel != "flint-inbox" || job.Locale != "en" {
		t.Fatalf("unexpected job: %s %s %s", job.Job, job.Data.Channel, job.Locale)
	}
	data, err := crypt.DecryptString(ctx, job.Data.Message)
	if err != nil {
		t.Fatal(err)
	}
	const route = `"route":{"Principal":{"Namespace":"host","Subject":"one"},"Partition":"north"}`
	const expected = `{` + route + `,"message":{"IdempotencyKey":"created-new","Kind":"review.created",
        "Title":"Ready","Message":"Stored","Destination":"reviews","Reference":"new"}}`
	var got, want map[string]any
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected notification payload: %+v", got)
	}

	const work = "queue:work database --queue office --stop-when-empty"
	c.Command(work).AssertSuccessful()
	assertConnectionCount(t, ctx, "office_inbox", 1)
	// Replay the original job, then deliver a pre-WithText JSON fixture through
	// the same worker. Keep the framework's own job envelope and test key.
	driver := queue.NewDatabaseDriver(db.From(ctx), "jobs")
	if err := driver.Push(ctx, "office", []byte(row.Payload), 0); err != nil {
		t.Fatal(err)
	}
	c.Command(work).AssertSuccessful()
	assertConnectionCount(t, ctx, "office_inbox", 1)
	const previous = `{` + route + `,"message":{"IdempotencyKey":"old","Kind":"review.created",
        "Title":"Legacy","Message":"History","Destination":"reviews","Reference":"old"}}`
	sealed, err := crypt.EncryptString(ctx, previous)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Payload), &envelope); err != nil {
		t.Fatal(err)
	}
	job.Data.Message = sealed
	envelope["data"], err = json.Marshal(job.Data)
	if err != nil {
		t.Fatal(err)
	}
	old, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Push(ctx, "office", old, 0); err != nil {
		t.Fatal(err)
	}
	c.Command(work).AssertSuccessful()
	assertConnectionCount(t, ctx, "jobs", 0)
	assertConnectionCount(t, ctx, "office_inbox", 2)
	legacy, err := db.Table("office_inbox").WhereEq("reference", "old").First[inbox.Text](ctx)
	if err != nil || legacy != (inbox.Text{Title: "Legacy", Message: "History"}) || calls != 1 {
		t.Fatalf("legacy delivery %+v, calls=%d, err=%v", legacy, calls, err)
	}
}
