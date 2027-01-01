package e2etest_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	audit "github.com/assurrussa/laravel-go-audit"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
	"github.com/gratiflow/flint-go/telemetry"
)

type aiSettingsDoc struct {
	Model   string `json:"model"`
	APIKey  string `json:"apiKey"`
	MaxToks int64  `json:"maxTokens"`
	Enabled bool   `json:"enabled"`
}

func TestTypedSettingsPageAndPanelActionsEndToEnd(t *testing.T) {
	t.Parallel()

	var auditMu sync.Mutex
	var loggedActions []string
	journal := audit.New(audit.Config{
		Authorize: func(context.Context, audit.Entry) error { return nil },
	})

	var actionRuns atomic.Int32
	var receivedTarget string

	settingsMod := flint.TypedSettingsPage(flint.TypedSettingsConfig[aiSettingsDoc]{
		ID:          "app.settings.ai",
		Path:        "/settings/ai",
		Title:       "AI settings",
		Titles:      map[string]string{"ru": "Настройки ИИ"},
		Description: "Configure model defaults.",
		StorageKey:  "ai.assistant",
		Defaults: func() aiSettingsDoc {
			return aiSettingsDoc{Model: "gpt-5-mini", MaxToks: 2048, Enabled: true}
		},
		Fields: []flint.Field{
			fields.Text("model", "Model", fields.Required()),
			fields.Password("apiKey", "API key", fields.Required()),
			fields.Integer("maxTokens", "Max tokens"),
			fields.Boolean("enabled", "Enabled"),
		},
	})

	opsMod := flint.Module{
		ID: "app.ops",
		DefaultAuthorize: func(r *web.Request) error {
			if r.Header.Get("X-Test-Account") == "denied" {
				return resource.ErrForbidden
			}
			return nil
		},
		Actions: []flint.PanelAction{
			{
				Key:     "purge_cache",
				Label:   "Purge cache",
				Confirm: true,
				Run: func(_ *web.Request, _ map[string]any) (resource.ActionEffect, error) {
					actionRuns.Add(1)
					return resource.ActionEffect{Notice: "Cache purged."}, nil
				},
			},
			{
				Key:   "sync_bucket",
				Label: "Sync bucket",
				Fields: []flint.Field{
					fields.Text("target", "Target", fields.Required()),
					fields.Integer("limit", "Limit"),
					fields.Boolean("dry_run", "Dry run"),
					fields.Select("region", "Region", []resource.Choice{{Value: "eu", Label: "Europe"}}),
					fields.MultiSelect("groups", "Groups", []resource.Choice{{Value: "a", Label: "A"}}),
					fields.Password("secret", "Secret"),
				},
				Run: func(_ *web.Request, values map[string]any) (resource.ActionEffect, error) {
					target, _ := values["target"].(string)
					if target == "forbidden" {
						return resource.ActionEffect{}, resource.ErrForbidden
					}
					if target == "invalid" {
						return resource.ActionEffect{}, &resource.ValidationError{Fields: map[string]string{"target": "Unknown bucket."}}
					}
					receivedTarget = target
					auditMu.Lock()
					loggedActions = append(loggedActions, target)
					auditMu.Unlock()
					return resource.ActionEffect{Notice: "Sync started.", Tone: "info"}, nil
				},
			},
		},
	}

	cfg := flint.Config{
		BasePath: "/office",
		Journal:  journal,
		ResolvePrincipal: func(r *web.Request) (flint.Principal, bool, error) {
			sub := r.Header.Get("X-Test-Account")
			return flint.Principal{Namespace: "host", Subject: sub}, sub != "", nil
		},
		Authorize: func(_ context.Context, p flint.Principal) error {
			if p.Subject == "blocked" {
				return resource.ErrForbidden
			}
			return nil
		},
	}
	secondSettingsMod := flint.TypedSettingsPage(flint.TypedSettingsConfig[aiSettingsDoc]{
		ID:         "app.settings.ai.fallback",
		Path:       "/settings/ai-fallback",
		Title:      "AI fallback",
		StorageKey: "ai.fallback",
		Defaults:   func() aiSettingsDoc { return aiSettingsDoc{Model: "gpt-4.1-mini"} },
		Fields:     []flint.Field{fields.Text("model", "Model", fields.Required())},
	})

	p := flint.New(
		cfg,
		flint.Dashboard(), flint.Sidebar(), flint.Breadcrumbs(), flint.Settings(),
		settingsMod, secondSettingsMod, opsMod,
	)
	opts := appearanceAppOptions(t, p, "rc2_")
	opts.Migrations = append(opts.Migrations, journal.Migrations()...)
	c := laraveltest.New(t, opts)
	c.Command("migrate --force").AssertSuccessful()

	actor := c.WithHeader("X-Test-Account", "alice")

	// Initial GET returns defaults and revision 0 for both typed settings pages.
	actor.Get("/office/settings/ai").
		AssertOK().
		AssertInertia("Flint/Settings/Typed").
		AssertProp("settings.revision", "0").
		AssertProp("settings.values.model", "gpt-5-mini")
	actor.Get("/office/settings/ai-fallback").
		AssertOK().
		AssertInertia("Flint/Settings/Typed").
		AssertProp("settings.values.model", "gpt-4.1-mini")

	// Invalid revision rejected with 400.
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "not-a-number",
		"values":   map[string]any{},
	}).AssertStatus(http.StatusBadRequest)

	// Missing required password fails with 422 when nothing saved yet.
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "0",
		"values":   map[string]any{"model": "gpt-5", "apiKey": "", "maxTokens": "4096", "enabled": true},
	}).AssertStatus(http.StatusUnprocessableEntity).AssertJSONPath("errors.apiKey", "This field is required.")

	// Invalid integer/boolean fields fail with 422.
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "0",
		"values":   map[string]any{"model": "gpt-5", "apiKey": "sk-secret-1", "maxTokens": "abc", "enabled": "nope"},
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Valid save stores secret, increments revision to 1, and never echoes secret back.
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "0",
		"values":   map[string]any{"model": "gpt-5", "apiKey": "sk-secret-1", "maxTokens": "4096", "enabled": true},
	}).AssertOK().
		AssertJSONPath("revision", "1").
		AssertJSONPath("values.apiKey", "").
		AssertJSONPath("hasSavedValues.apiKey", true)

	// Second save with blank apiKey keeps existing secret (keep-on-blank).
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "1",
		"values":   map[string]any{"model": "gpt-5-pro", "apiKey": "", "maxTokens": 8192, "enabled": false},
	}).AssertOK().
		AssertJSONPath("revision", "2").
		AssertJSONPath("values.model", "gpt-5-pro").
		AssertJSONPath("hasSavedValues.apiKey", true)

	// Stale revision returns 409 Conflict.
	actor.PostJSON("/office/settings/ai", map[string]any{
		"revision": "1",
		"values":   map[string]any{"model": "stale", "apiKey": ""},
	}).AssertStatus(http.StatusConflict)

	// PanelActionURL helper respects base path.
	if got := flint.PanelActionURL(c.Context(), "purge_cache"); !strings.HasSuffix(got, "/_actions/purge_cache") {
		t.Fatalf("unexpected PanelActionURL: %q", got)
	}

	// Confirmed PanelAction requires confirmation.
	actor.PostJSON("/office/_actions/purge_cache", map[string]any{"confirmed": false}).
		AssertStatus(http.StatusUnprocessableEntity)
	actor.PostJSON("/office/_actions/purge_cache", map[string]any{"confirmed": true}).
		AssertOK().
		AssertJSONPath("ok", true).
		AssertJSONPath("effect.notice", "Cache purged.")
	if actionRuns.Load() != 1 {
		t.Fatalf("expected 1 purge_cache run, got %d", actionRuns.Load())
	}

	// A direct POST cannot bypass the options on the custom page.
	form, err := flint.PanelActionForm(opsMod.Actions[1])
	if err != nil || len(form.Choices["region"]) != 1 || len(form.Choices["groups"]) != 1 || len(form.InitialValues) != 0 {
		t.Fatalf("unexpected panel form: %+v, %v", form, err)
	}
	for key, bad := range map[string]any{"region": "gone", "groups": []string{"a", "a"}} {
		actor.PostJSON("/office/_actions/sync_bucket", map[string]any{"values": map[string]any{"target": "failed", key: bad}}).
			AssertStatus(http.StatusUnprocessableEntity).AssertJSONPath("errors."+key, "Select an available option.")
	}
	if receivedTarget != "" {
		t.Fatalf("invalid choice reached handler: %q", receivedTarget)
	}

	// Parameterized PanelAction validates fields, respects DefaultAuthorize, and logs audit entry.
	c.WithHeader("X-Test-Account", "denied").
		PostJSON("/office/_actions/sync_bucket", map[string]any{"values": map[string]any{"target": "media"}}).
		AssertStatus(http.StatusForbidden)
	actor.PostJSON("/office/_actions/sync_bucket", map[string]any{"values": map[string]any{"target": ""}}).
		AssertStatus(http.StatusUnprocessableEntity)
	actor.PostJSON("/office/_actions/sync_bucket", map[string]any{"values": map[string]any{"target": "invalid"}}).
		AssertStatus(http.StatusUnprocessableEntity).AssertJSONPath("errors.target", "Unknown bucket.")
	actor.PostJSON("/office/_actions/sync_bucket", map[string]any{"values": map[string]any{"target": "forbidden"}}).
		AssertStatus(http.StatusForbidden)
	actor.PostJSON("/office/_actions/sync_bucket", map[string]any{
		"values": map[string]any{"target": "media", "limit": 50, "dry_run": true},
	}).AssertOK().AssertJSONPath("ok", true).AssertJSONPath("effect.notice", "Sync started.")
	if receivedTarget != "media" {
		t.Fatalf("expected sync_bucket target 'media', got %q", receivedTarget)
	}
}

func broadcastInbox(t *testing.T, options inbox.Options) (*flint.Panel, *laraveltest.Client) {
	t.Helper()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "inbox-broadcast.sqlite")
	owner := flint.Principal{Namespace: "host", Subject: "owner"}
	alice := flint.Principal{Namespace: "host", Subject: "alice"}
	bob := flint.Principal{Namespace: "host", Subject: "bob"}
	disabled := flint.Principal{Namespace: "host", Subject: "disabled"}

	cfg := flint.Config{
		BasePath: "/office",
		ResolvePrincipal: func(r *web.Request) (flint.Principal, bool, error) {
			sub := r.Header.Get("X-Test-Account")
			return flint.Principal{Namespace: "host", Subject: sub}, sub != "", nil
		},
	}
	accessMod := access.Module(access.Config{
		Permissions: []string{"reports.view"},
		Policies: &access.Policies{
			Admission: func(_ context.Context, req access.AdmissionRequest, view access.SnapshotView) (access.AdmissionDecision, error) {
				member, err := view.Member()
				return access.AdmissionDecision{Allowed: member && req.Principal != disabled}, err
			},
		},
		VerifyBootstrapTarget: func(_ context.Context, pr flint.Principal) error {
			if pr == owner {
				return nil
			}
			return resource.ErrForbidden
		},
	})
	p := flint.New(cfg, flint.Sidebar(), flint.Breadcrumbs(), accessMod, flint.Locale(), inbox.Module(options))
	opts := appearanceAppOptions(t, p, "bcast_")
	opts.Env = opts.Env.With(map[string]string{"DATABASE_URL": dsn, "QUEUE_CONNECTION": "database"})
	opts.Migrations = []db.Migration{{Name: "2026_12_01_000000_queue", Run: queue.CreateTables}}
	c := laraveltest.New(t, opts)
	c.Command("migrate --force").AssertSuccessful()
	c.Command("flint:admin:access:bootstrap host owner").AssertSuccessful()

	if err := p.Access().Start(c.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Access().Stop)
	if err := p.Access().WaitReady(c.Context()); err != nil {
		t.Fatal(err)
	}

	ownerCtx := flint.WithPrincipal(c.Context(), owner)
	snap, err := p.Access().Read(ownerCtx)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := p.Access().CreateRole(ownerCtx, snap.Generation, access.Role{
		ID: "editors", Name: "Editors", Permissions: []string{"reports.view"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []flint.Principal{alice, bob, disabled} {
		gen, err = p.Access().Change(ownerCtx, access.Change{
			ExpectedGeneration: gen, Operation: access.AddMember, Principal: member,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	gen, err = p.Access().AssignRole(ownerCtx, gen, access.Assignment{Principal: disabled, RoleID: "editors"})
	if err != nil {
		t.Fatal(err)
	}
	// Assign alice globally + in team/1 (dedup check), bob only in team/2.
	gen, err = p.Access().AssignRole(ownerCtx, gen, access.Assignment{Principal: alice, RoleID: "editors"})
	if err != nil {
		t.Fatal(err)
	}
	gen, err = p.Access().AssignRole(ownerCtx, gen, access.Assignment{
		Principal: alice, RoleID: "editors", Scope: access.ScopeRef{Kind: "team", ID: "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	gen, err = p.Access().AssignRole(ownerCtx, gen, access.Assignment{
		Principal: bob, RoleID: "editors", Scope: access.ScopeRef{Kind: "team", ID: "2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitAccessGeneration(t, p, gen)
	return p, c
}

func TestInboxBroadcastRoleAndAdmins(t *testing.T) {
	t.Parallel()
	p, c := broadcastInbox(t, inbox.Options{})
	// NotifyRole scoped to team/1 delivers to alice (global + team/1, deduped to 1), skips bob (team/2).
	longKey := strings.Repeat("k", 250)
	if err := p.Inbox().NotifyRole(c.Context(), "editors", inbox.Message{
		IdempotencyKey: longKey,
		Kind:           "deploy.done",
		Title:          "Deploy finished",
		Message:        "Build 42 deployed.",
	}, access.ScopeRef{Kind: "team", ID: "1"}); err != nil {
		t.Fatalf("NotifyRole failed: %v", err)
	}
	c.WithHeader("X-Test-Account", "alice").GetJSON("/office/notifications/summary").AssertOK().AssertJSONPath("unread", 1)
	c.WithHeader("X-Test-Account", "bob").GetJSON("/office/notifications/summary").AssertOK().AssertJSONPath("unread", 0)

	// QueueRole queues notification for bob in team/2.
	if err := p.Inbox().QueueRole(c.Context(), "editors", inbox.Message{
		IdempotencyKey: "queued-role-1",
		Kind:           "deploy.done",
		Title:          "Queued role notice",
	}, access.ScopeRef{Kind: "team", ID: "2"}); err != nil {
		t.Fatalf("QueueRole failed: %v", err)
	}

	// NotifyAdmins delivers to owner, alice, and bob.
	if err := p.Inbox().NotifyAdmins(c.Context(), inbox.Message{
		IdempotencyKey: "admins-1",
		Kind:           "system.alert",
		Title:          "System notice",
	}); err != nil {
		t.Fatalf("NotifyAdmins failed: %v", err)
	}
	c.WithHeader("X-Test-Account", "owner").GetJSON("/office/notifications/summary").AssertOK().AssertJSONPath("unread", 1)
	c.WithHeader("X-Test-Account", "bob").GetJSON("/office/notifications/summary").AssertOK().AssertJSONPath("unread", 1)

	// QueueAdmins queues for all members without error.
	if err := p.Inbox().QueueAdmins(c.Context(), inbox.Message{
		IdempotencyKey: "admins-q-1",
		Kind:           "system.alert",
		Title:          "Queued system notice",
	}); err != nil {
		t.Fatalf("QueueAdmins failed: %v", err)
	}

	// Invalid message fails validation.
	if err := p.Inbox().NotifyAdmins(c.Context(), inbox.Message{}); err == nil {
		t.Fatal("expected invalid inbox message to fail")
	}
	assertConnectionCount(t, c.Context(), "jobs", 5)
	c.Command("queue:work --stop-when-empty").AssertSuccessful()
	assertConnectionCount(t, c.Context(), "bcast_inbox", 9)

	// 2. IndependentAuth without Access resolves active accounts for NotifyAdmins.
	indDSN := "sqlite:" + filepath.Join(t.TempDir(), "inbox-indep.sqlite")
	indPanel := flint.New(
		flint.Config{BasePath: "/office"},
		flint.Sidebar(), flint.Breadcrumbs(), adminauth.Module(), inbox.Module(),
	)
	indOpts := appearanceAppOptions(t, indPanel, "ind_")
	indOpts.Env = indOpts.Env.With(map[string]string{"DATABASE_URL": indDSN})
	indClient := laraveltest.New(t, indOpts)
	indClient.Command("migrate --force").AssertSuccessful()
	indClient.Command("flint:admin:create owner@example.test",
		laraveltest.Answer("Administrator password", "StrongPassw0rd!"),
		laraveltest.Answer("Repeat the administrator password", "StrongPassw0rd!"),
	).AssertSuccessful()
	if err := indPanel.Inbox().NotifyAdmins(indClient.Context(), inbox.Message{
		IdempotencyKey: "ind-admin-1",
		Kind:           "system.alert",
		Title:          "Welcome admin",
	}); err != nil {
		t.Fatalf("IndependentAuth NotifyAdmins failed: %v", err)
	}
	if err := indPanel.Inbox().NotifyRole(indClient.Context(), "editors", inbox.Message{
		IdempotencyKey: "ind-role-1", Kind: "system.alert", Title: "No access",
	}); !errors.Is(err, flint.ErrOperationUnavailable) {
		t.Fatalf("expected ErrOperationUnavailable without Access, got %v", err)
	}
}

type captureObserver struct {
	mu         sync.Mutex
	events     []telemetry.Event
	onRecovery func(telemetry.Event)
}

func (o *captureObserver) Install(*laravel.Options) {}

func (o *captureObserver) Observe(_ context.Context, ev telemetry.Event) {
	o.mu.Lock()
	o.events = append(o.events, ev)
	o.mu.Unlock()
	if ev.Kind == "embedded_recovery" && o.onRecovery != nil {
		o.onRecovery(ev)
	}
}

var embeddedBgPingChans sync.Map

type embeddedBgBarrier struct {
	started, release chan struct{}
}

type embeddedBgPingJob struct {
	ID string `json:"id"`
}

func (j embeddedBgPingJob) Handle(ctx context.Context) error {
	raw, _ := embeddedBgPingChans.LoadAndDelete(j.ID)
	barrier, ok := raw.(embeddedBgBarrier)
	if !ok {
		return errors.New("unknown or repeated embedded job")
	}
	close(barrier.started)
	<-barrier.release
	return ctx.Err()
}

func TestWithEmbeddedBackgroundProcessesQueueAndDrains(t *testing.T) {
	t.Parallel()

	obs := &captureObserver{}
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "embedded-bg.sqlite")
	bg := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
		Queues: []flint.EmbeddedQueueWorker{{
			Connection:   "database",
			Queues:       []string{"default"},
			Concurrency:  1,
			PollInterval: 15 * time.Millisecond,
		}},
		RecoveryInterval: 20 * time.Millisecond,
		DrainTimeout:     2 * time.Second,
	})
	reloc := flint.RelocateNavigation("flint.settings", "ops.group",
		flint.RelocateOrder(5),
		flint.RelocateIcon(flint.IconSettings),
		flint.RelocateTitle("Preferences"),
	)
	groupMod := flint.Module{
		ID:         "ops.group",
		Navigation: []flint.Navigation{flint.MenuGroup("ops.group", "Operations")},
	}
	p := flint.New(flint.Config{
		Observer:  obs,
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Dashboard(), flint.Sidebar(), flint.Breadcrumbs(), flint.Settings(), groupMod, reloc, bg)

	barrier := embeddedBgBarrier{started: make(chan struct{}), release: make(chan struct{})}
	jobID := t.Name()
	embeddedBgPingChans.Store(jobID, barrier)
	t.Cleanup(func() { embeddedBgPingChans.Delete(jobID) })

	opts := laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV":          "testing",
			"APP_KEY":          crypt.GenerateKey(crypt.AES256CBC),
			"DATABASE_URL":     dsn,
			"QUEUE_CONNECTION": "database",
		}),
		Drivers:    []db.Driver{sqlite.Driver},
		Packages:   []laravel.Package{p},
		Migrations: []db.Migration{{Name: "2026_12_01_000000_queue", Run: queue.CreateTables}},
		Jobs:       []any{embeddedBgPingJob{}},
	}
	p.InstallOptions(&opts)

	c := laraveltest.New(t, opts)
	c.Command("migrate --force").AssertSuccessful()

	if _, err := queue.Dispatch(c.Context(), embeddedBgPingJob{ID: jobID}); err != nil {
		t.Fatalf("queue.Dispatch failed: %v", err)
	}

	runCtx, stop := context.WithCancel(c.Context())
	defer stop()
	err := p.RunServerRuntime(runCtx, func(ctx context.Context) error {
		defer close(barrier.release)
		select {
		case <-barrier.started:
			// Stop reservations while Handle is active. Its job context must survive.
			stop()
			return nil
		case <-time.After(3 * time.Second):
			return errors.New("timed out waiting for embedded worker to process job")
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatalf("RunServerRuntime failed: %v", err)
	}
	assertConnectionCount(t, c.Context(), "jobs", 0)
	obs.mu.Lock()
	defer obs.mu.Unlock()
	var processed int
	for _, ev := range obs.events {
		switch ev.Kind {
		case "embedded_worker":
			if ev.Name != "database" || ev.Outcome != "ok" {
				t.Errorf("unexpected worker result: %+v", ev)
			}
			processed++
		case "embedded_recovery":
			t.Errorf("unexpected recovery without invitations, database workflows or maintenance: %+v", ev)
		}
	}
	if processed != 1 {
		t.Fatalf("processed %d jobs, want one: %v", processed, obs.events)
	}
}
