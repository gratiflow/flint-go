package e2etest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/workflow"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/invitations"
	"github.com/gratiflow/flint-go/telemetry"
	"github.com/gratiflow/flint-go/workflows/admininvite"
)

func TestEmbeddedInvitationRecovery(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		name   string
		driver db.Driver
		env    string
	}{
		{"SQLite", sqlite.Driver, ""},
		{"PostgreSQL", postgres.Driver, "FLINT_TEST_EMBEDDED_RECOVERY_POSTGRES_URL"},
		{"MySQL", mysql.Driver, "FLINT_TEST_EMBEDDED_RECOVERY_MYSQL_URL"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(fixture.env)
			if fixture.env == "" {
				dsn = "sqlite:" + filepath.Join(t.TempDir(), "recovery.sqlite")
			} else if dsn == "" {
				t.Skip("provide an isolated database: " + fixture.env)
			}
			checkEmbeddedRecovery(t, fixture.driver, dsn)
		})
	}
}

const recoveryPrefix = "startup_"

func checkEmbeddedRecovery(t *testing.T, driver db.Driver, dsn string) {
	t.Helper()
	mailbox := make(accountRecoveryMailbox, 8)
	opts := laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": recoveryOrigin,
			"DATABASE_URL": dsn, "FLINT_TABLE_PREFIX": recoveryPrefix, "BCRYPT_ROUNDS": "4",
			"QUEUE_CONNECTION": "database", "WORKFLOW_STORE": "database",
		}),
		Drivers: []db.Driver{driver},
		Migrations: []db.Migration{
			{Name: "2026_12_06_100001_create_queue_tables", Run: queue.CreateTables},
			{Name: "2026_12_06_100002_create_workflow_tables", Run: workflow.CreateTables},
		},
	}
	boot := func(cfg flint.EmbeddedBackgroundConfig) (*laraveltest.Client, *flint.Panel, *recoveryObserver) {
		observer := &recoveryObserver{events: make(chan telemetry.Event, 8)}
		panel := flint.New(flint.Config{BasePath: "/panel", Observer: observer},
			adminauth.Module(adminauth.Config{Invitations: true, Security: adminauth.SecurityConfig{Mail: mailbox}}),
			flint.Settings(), access.Module(access.Config{Administrators: true}), flint.WithEmbeddedBackground(cfg),
		)
		opts.Packages = []laravel.Package{panel}
		return laraveltest.New(t, opts), panel, observer
	}

	// Lose the sole advance job after Start has committed both the workflow and
	// the invitation's started marker. No worker can consume a premature retry.
	cfg := flint.EmbeddedBackgroundConfig{RecoveryInterval: time.Hour}
	app, panel, obs := boot(cfg)
	app.Command("migrate --force").AssertSuccessful()
	app.Command("flint:admin:create "+recoveryEmail, laraveltest.Answer("Administrator password", recoveryPassword),
		laraveltest.Answer("Repeat the administrator password", recoveryPassword)).AssertSuccessful()
	ctx := app.Context()
	owner, err := db.SelectOne[int64](ctx, "SELECT id FROM startup_admin_accounts WHERE email = ?", recoveryEmail)
	if err != nil {
		t.Fatal(err)
	}
	service := invitations.Service{Prefix: recoveryPrefix}
	lost, err := service.Issue(ctx, owner, "lost@example.test", "en", "Flint")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Start(ctx, lost); err != nil {
		t.Fatal(err)
	}
	run := invitationRuns(t, ctx, 1)[lost.ID]
	if run.ID == "" || run.Status != workflow.Pending || run.WakeAt.IsZero() {
		t.Fatal("expected a pending invitation workflow with a scheduled wake-up")
	}
	jobs := db.Table("jobs").WhereEq("queue", run.Queue)
	if n, err := jobs.Delete(ctx); err != nil || n != 1 {
		t.Fatalf("removed %d jobs, want one advance: %v", n, err)
	}
	app.TravelTo(run.WakeAt.Add(14 * time.Minute))
	obs.serve(t, ctx, panel, 1, nil)
	if queued, err := jobs.Exists(ctx); err != nil || queued || len(mailbox) != 0 {
		t.Fatalf("workflow retried inside the grace period: queued=%v, mail=%d, err=%v", queued, len(mailbox), err)
	}

	// Simulate a second crash between issuing another invitation and starting
	// its workflow. Restart with the same database, key and mail transport.
	saved, err := service.Issue(ctx, owner, "saved@example.test", "en", "Flint")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Queues = []flint.EmbeddedQueueWorker{{PollInterval: 10 * time.Millisecond}}
	app, panel, obs = boot(cfg)
	now := run.WakeAt.Add(16 * time.Minute)
	app.TravelTo(now)
	ctx = app.Context()
	deliveries := obs.serve(t, ctx, panel, 1, mailbox)
	runs := invitationRuns(t, ctx, 2)
	if runs[lost.ID].ID != run.ID || runs[saved.ID].ID == "" {
		t.Fatal("recovery must resume the original run and create one run for the unstarted invitation")
	}
	if len(mailbox) != 0 {
		t.Fatal("received additional emails on startup")
	}
	checkRecoveredInvites(t, ctx, runs, deliveries)

	// A fresh server and a subsequent tick must reuse both results.
	cfg.RecoveryInterval = 50 * time.Millisecond
	app, panel, obs = boot(cfg)
	app.TravelTo(now.Add(time.Minute))
	ctx = app.Context()
	obs.serve(t, ctx, panel, 2, nil)
	if len(mailbox) != 0 {
		t.Fatalf("restart sent %d additional emails", len(mailbox))
	}
	checkRecoveredInvites(t, ctx, runs, deliveries)
}

type recoveryObserver struct {
	telemetry.NoopObserver
	events chan telemetry.Event
}

func (o *recoveryObserver) Observe(ctx context.Context, event telemetry.Event) {
	if event.Kind == "embedded_recovery" {
		select {
		case o.events <- event:
		case <-ctx.Done():
		}
	}
}

func (o *recoveryObserver) serve(
	t *testing.T, ctx context.Context, panel *flint.Panel, cycles int, mail accountRecoveryMailbox,
) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	deliveries := map[string]string{}
	start := time.Now()
	err := panel.RunServerRuntime(ctx, func(ctx context.Context) error {
		for i := range cycles {
			for _, name := range []string{"invitations", "workflows"} {
				select {
				case event := <-o.events:
					if event.Name != name || event.Outcome != "ok" {
						return fmt.Errorf("expected successful %s recovery, got %+v", name, event)
					}
				case <-ctx.Done():
					return fmt.Errorf("waiting for %s recovery: %w", name, ctx.Err())
				}
			}
			t.Logf("recovery pass %d after %v", i+1, time.Since(start))
		}
		for mail != nil && len(deliveries) < 2 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("received %d of 2 emails: %w", len(deliveries), ctx.Err())
			case msg := <-mail:
				if msg.Event != "admin_invite" || msg.ID == "" || deliveries[msg.To] != "" {
					return errors.New("unexpected or repeated invitation email")
				}
				deliveries[msg.To] = msg.ID
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return deliveries
}

func invitationRuns(t *testing.T, ctx context.Context, count int) map[string]workflow.RunRecord {
	t.Helper()
	runs, err := workflow.From(ctx).Store().List(ctx, workflow.Filter{Workflow: "flint.admin-invitation.v1"})
	if err != nil || len(runs) != count {
		t.Fatalf("invitation runs = %d, want %d: %v", len(runs), count, err)
	}
	result := make(map[string]workflow.RunRecord, count)
	for _, run := range runs {
		var input admininvite.Invitation
		if err := json.Unmarshal([]byte(run.Input), &input); err != nil {
			t.Fatal(err)
		}
		result[input.ID] = run
	}
	return result
}

func checkRecoveredInvites(t *testing.T, ctx context.Context, want map[string]workflow.RunRecord, mail map[string]string) {
	t.Helper()
	runs := invitationRuns(t, ctx, 2)
	if len(mail) != 2 || mail["saved@example.test"] == "" || mail["lost@example.test"] == "" {
		t.Fatal("expected exactly one delivery to each recipient")
	}
	count, err := db.Table("startup_admin_outbox").WhereEq("event", "admin_invite").Count(ctx)
	if err != nil || count != 2 {
		t.Fatalf("outbox contains %d invitations, want 2: %v", count, err)
	}
	for id, original := range want {
		run := runs[id]
		if run.ID != original.ID || run.Status != workflow.Waiting {
			t.Fatalf("expected run %s to be waiting for acceptance, got %s (%s)", original.ID, run.ID, run.Status)
		}
		steps, err := workflow.From(ctx).Store().Entries(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		completed := 0
		for _, step := range steps {
			if step.Name == "queue delivery" && step.Status == workflow.Completed {
				completed++
			}
		}
		if completed != 1 {
			t.Fatalf("workflow has %d completed delivery steps, want one", completed)
		}
		row, err := db.Table("startup_admin_invites").WhereEq("id", id).First[invitations.Record](ctx)
		if err != nil || !row.Started || row.DeliveryID == "" || row.DeliveryID != mail[row.Email] {
			t.Fatalf("missing or replaced invitation delivery: %v", err)
		}
		ok, err := db.Table("startup_admin_outbox").WhereEq("id", row.DeliveryID).WhereEq("status", "accepted").
			WhereEq("attempts", 1).WhereNull("payload").Exists(ctx)
		if err != nil || !ok {
			t.Fatalf("expected one settled delivery with cleared payload: %v", err)
		}
	}
}
