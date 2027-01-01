package e2etest_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/commands"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/telemetry"
)

func TestBaseModulesHostAppearanceReadOnlyUntilExplicitPolicy(t *testing.T) {
	t.Parallel()

	resolve := func(r *web.Request) (flint.Principal, bool, error) {
		sub := r.Header.Get("X-Staff")
		return flint.Principal{Namespace: "staff", Subject: sub}, sub != "", nil
	}
	admitAnyStaff := func(_ context.Context, p flint.Principal) error {
		if p.Subject == "alice" || p.Subject == "manager" {
			return nil
		}
		return resource.ErrForbidden
	}

	// Default BaseModules() without Access keeps global ProjectAppearance read-only.
	pReadOnly := flint.New(flint.Config{
		BasePath:         "/admin",
		ResolvePrincipal: resolve,
		Authorize:        admitAnyStaff,
	}, flint.BaseModules()...)
	appRO := laraveltest.New(t, appearanceAppOptions(t, pReadOnly, "base_ro_"))
	appRO.Command("migrate --force").AssertSuccessful()

	aliceRO := appRO.WithHeader("X-Staff", "alice")
	aliceRO.Get("/admin").AssertOK()
	aliceRO.PostJSON("/admin/settings/brand", map[string]any{
		"revision": "1", "name": "Hijacked Brand",
	}).AssertStatus(http.StatusForbidden)

	// Explicit WithAppearancePolicy grants global brand writes only to authorized managers.
	pExplicit := flint.New(flint.Config{
		BasePath:         "/admin",
		ResolvePrincipal: resolve,
		Authorize:        admitAnyStaff,
	}, flint.BaseModules(flint.WithAppearancePolicy(func(_ context.Context, p flint.Principal) error {
		if p.Subject == "manager" {
			return nil
		}
		return resource.ErrForbidden
	}))...)
	appExp := laraveltest.New(t, appearanceAppOptions(t, pExplicit, "base_exp_"))
	appExp.Command("migrate --force").AssertSuccessful()

	appExp.WithHeader("X-Staff", "alice").PostJSON("/admin/settings/brand", map[string]any{
		"revision": "1", "name": "Denied",
	}).AssertStatus(http.StatusForbidden)
	appExp.WithHeader("X-Staff", "manager").PostJSON("/admin/settings/brand", map[string]any{
		"revision": "1", "name": "Official Brand",
	}).AssertStatus(http.StatusOK)
}

func TestInstallHostFullScaffoldAndFirstLoginFlow(t *testing.T) {
	t.Parallel()

	// Verify flint:install --preset=full --auth=host generates working Access + Run wiring.
	tmp := t.TempDir()
	lines, err := commands.RunInstall(t.Context(), commands.InstallConfig{
		Client: "react",
		Auth:   "host",
		Preset: "full",
		Dir:    filepath.Join(tmp, "panel"),
		Force:  true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Join(lines, "\n")
	if !strings.Contains(out, "flint:admin:access:bootstrap") ||
		!strings.Contains(out, ".Run(options)") ||
		!strings.Contains(out, "export DATABASE_URL=sqlite:./panel.sqlite") {
		t.Fatalf("unexpected host+full install output:\n%s", out)
	}
	srcBytes, err := os.ReadFile(filepath.Join(tmp, "panel", "panel.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(srcBytes)
	for _, want := range []string{"flint.FullModules(", "flint.WithAccess(", "VerifyBootstrapTarget", "access.Policies{"} {
		if !strings.Contains(src, want) {
			t.Fatalf("generated host+full panel.go missing %q:\n%s", want, src)
		}
	}

	// End-to-end verification of the generated host + full pattern on SQLite.
	authorize := func(_ context.Context, p flint.Principal) error {
		if p.Namespace == "staff" && (p.Subject == "mgr-1" || p.Subject == "staff-2") {
			return nil
		}
		return flint.ErrForbidden
	}
	verifyManager := func(_ context.Context, p flint.Principal) error {
		if p.Namespace == "staff" && p.Subject == "mgr-1" {
			return nil
		}
		return flint.ErrForbidden
	}
	panel := flint.New(flint.Config{
		BasePath: "/admin",
		ResolvePrincipal: func(r *web.Request) (flint.Principal, bool, error) {
			sub := r.Header.Get("X-User")
			return flint.Principal{Namespace: "staff", Subject: sub}, sub != "", nil
		},
	}, flint.FullModules(
		flint.WithAccess(access.Config{
			Policies: &access.Policies{
				Admission: func(
					ctx context.Context, req access.AdmissionRequest, view access.SnapshotView,
				) (access.AdmissionDecision, error) {
					if err := authorize(ctx, req.Principal); err != nil {
						if errors.Is(err, flint.ErrForbidden) {
							return access.AdmissionDecision{}, nil
						}
						return access.AdmissionDecision{}, err
					}
					member, err := view.Member()
					return access.AdmissionDecision{Allowed: member}, err
				},
			},
			VerifyBootstrapTarget: verifyManager,
		}),
		flint.WithoutOperations(),
		flint.WithoutQueueMonitor(),
		flint.WithoutWorkflowMonitor(),
	)...)

	opts := appearanceAppOptions(t, panel, "hostfull_")
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()

	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	defer panel.Access().Stop()
	if err := panel.Access().WaitReady(app.Context()); err != nil {
		t.Fatal(err)
	}

	// Ordinary user & unbootstrapped staff receive 403.
	app.WithHeader("X-User", "regular").Get("/admin").AssertStatus(http.StatusForbidden)
	app.WithHeader("X-User", "staff-2").Get("/admin").AssertStatus(http.StatusForbidden)

	// Bootstrap first manager and reload Access snapshot.
	app.Command("flint:admin:access:bootstrap staff mgr-1").AssertSuccessful()
	panel.Access().Stop()
	if err := panel.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	if err := panel.Access().WaitReady(app.Context()); err != nil {
		t.Fatal(err)
	}

	// Bootstrapped manager gets HTTP 200 on both /admin and /admin/access.
	app.WithHeader("X-User", "mgr-1").Get("/admin").AssertOK()
	app.WithHeader("X-User", "mgr-1").Get("/admin/access").AssertOK()
}

func TestEmbeddedBackgroundOperationsMaintenanceValidationAndExecution(t *testing.T) {
	t.Parallel()

	key := crypt.GenerateKey(crypt.AES256CBC)
	badTimeout := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{RecoveryTaskTimeout: -time.Nanosecond})
	if err := badTimeout.Validate(); err == nil {
		t.Fatal("accepted a negative recovery task timeout")
	}

	// Misconfiguration: OperationsMaintenance: true without a queue worker covering operations queue.
	dirBad := t.TempDir()
	badPanel := flint.New(flint.Config{
		BasePath:  "/admin",
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(
		operations.Module(operations.Config{Connection: "database", Queue: "flint-operations", Disk: "local"}),
		flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
			Queues:                []flint.EmbeddedQueueWorker{{Connection: "database", Queues: []string{"default"}}},
			OperationsMaintenance: true,
			IsolatedRecovery:      true,
		}),
	)...)
	badOpts := appearanceAppOptions(t, badPanel, "emb_bad_")
	badOpts.Env = badOpts.Env.With(map[string]string{
		"APP_KEY":          key,
		"QUEUE_CONNECTION": "database",
	})
	badOpts.Configure = func(c *config.Config, _ *config.Env) {
		c.Filesystems.Disks["local"] = config.LocalDisk{Root: filepath.Join(dirBad, "disk")}
	}
	badOpts.Migrations = append(badOpts.Migrations, db.Migration{
		Name: "0001_01_01_000002_create_jobs_table", Run: queue.CreateTables,
	})
	badApp := laraveltest.New(t, badOpts)
	badApp.Command("migrate --force").AssertSuccessful()
	badApp.Command("flint:doctor").AssertFailed().
		AssertOutputContains("OperationsMaintenance requires a queue worker polling")
	if err := badPanel.RunServerRuntime(badApp.Context(), func(context.Context) error {
		t.Error("served with an uncovered operations queue")
		return nil
	}); err == nil ||
		!strings.Contains(err.Error(), "OperationsMaintenance requires a queue worker polling") {
		t.Fatalf("expected RunServerRuntime to reject uncovered operations queue, got %v", err)
	}

	// Valid configuration: embedded worker polls flint-operations with OperationsMaintenance: true.
	dirOK := t.TempDir()
	recovered := map[string]chan telemetry.Event{"operations": make(chan telemetry.Event), "workflows": make(chan telemetry.Event)}
	stopped := make(chan struct{})
	observer := &captureObserver{onRecovery: func(event telemetry.Event) {
		select {
		case recovered[event.Name] <- event:
		case <-stopped:
		}
	}}
	okPanel := flint.New(flint.Config{
		BasePath:  "/admin",
		Observer:  observer,
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(
		operations.Module(operations.Config{Connection: "database", Queue: "flint-operations", Disk: "local"}),
		flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
			Queues: []flint.EmbeddedQueueWorker{{
				Connection:   "database",
				Queues:       []string{"flint-operations"},
				Concurrency:  1,
				PollInterval: 20 * time.Millisecond,
			}},
			OperationsMaintenance: true,
			WorkflowRecovery:      new(true),
			IsolatedRecovery:      true,
			RecoveryInterval:      50 * time.Millisecond,
			DrainTimeout:          2 * time.Second,
		}),
	)...)
	okOpts := appearanceAppOptions(t, okPanel, "emb_ok_")
	okOpts.Env = okOpts.Env.With(map[string]string{
		"APP_KEY":          key,
		"QUEUE_CONNECTION": "database",
	})
	okOpts.Configure = func(c *config.Config, _ *config.Env) {
		c.Filesystems.Disks["local"] = config.LocalDisk{Root: filepath.Join(dirOK, "disk")}
	}
	okOpts.Migrations = append(okOpts.Migrations, db.Migration{
		Name: "0001_01_01_000002_create_jobs_table", Run: queue.CreateTables,
	})
	okApp := laraveltest.New(t, okOpts)
	okApp.Command("migrate --force").AssertSuccessful()
	okApp.Command("flint:doctor --strict").AssertSuccessful().
		AssertOutputContains("maintenance enabled via WithEmbeddedBackground")

	// Seed an expired ready operation and verify embedded maintenance expires it inside RunServerRuntime.
	opCtx := panelstore.WithPrefix(okApp.Context(), "emb_ok_")
	past := time.Now().Add(-time.Hour).UnixMilli()
	if err := db.Table(panelstore.Table(opCtx, "operations")).On(db.From(opCtx).Writer()).Insert(opCtx, db.Values{
		"id": "op-expired-1", "owner": "staff:1", "command_key": "cmd-1", "digest": "dig-1",
		"kind": "export", "format": "csv", "status": "ready", "resource": "orders",
		"successor": "", "code": "", "payload": `{"file":"stale"}`,
		"attempt": 1, "processed": 1, "total": 1, "rows_count": 1,
		"skipped": 0, "unread": 0, "created_at": past,
		"expires_at": past, "purge_at": time.Now().Add(time.Hour).UnixMilli(),
		"next_at": past, "dismissed_at": 0,
		"exec_ref": "", "exec_store": "", "exec_binding": "",
		"exec_ack": 0, "exec_version": 1, "exec_writes": 0, "exec_deadline": 0,
	}); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithTimeout(okApp.Context(), 3*time.Second)
	defer cancel()
	if err := okPanel.RunServerRuntime(runCtx, func(ctx context.Context) error {
		defer close(stopped)
		ctx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		// Hold workflow telemetry until operations has independently finished.
		for _, name := range []string{"operations", "workflows"} {
			select {
			case event := <-recovered[name]:
				if event.Outcome != "ok" {
					return errors.New("embedded " + name + " recovery failed")
				}
			case <-ctx.Done():
				return errors.New("timed out waiting for embedded " + name + " recovery")
			}
		}
		status, err := db.Table(panelstore.Table(opCtx, "operations")).
			WhereEq("id", "op-expired-1").Select("status").First[string](ctx)
		if err != nil {
			return err
		}
		if status != "expired" {
			return errors.New("embedded operations maintenance did not expire stale operation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSSOOnlyValidationAndArgon2idHTTPLoginUpgrade(t *testing.T) {
	t.Parallel()

	// SignInSSOOnly without any SSO provider must fail registration cleanly.
	invalidSSO := flint.New(flint.Config{BasePath: "/admin"}, flint.BaseModules(
		flint.WithIndependentAuth(adminauth.Config{SignInMode: adminauth.SignInSSOOnly}),
	)...)
	invalidOpts := appearanceAppOptions(t, invalidSSO, "sso_err_")
	invalidOpts.Env = invalidOpts.Env.With(map[string]string{"APP_URL": recoveryOrigin})
	if _, err := laravel.New(invalidOpts); err == nil {
		t.Fatal("expected SignInSSOOnly without providers to fail registration")
	}

	// Independent auth with opt-in Argon2id PasswordHasher + SeedStarterRoles:
	// an existing bcrypt admin signs in via HTTP and is transparently rehashed to PHC Argon2id.
	argonHasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{
		Algorithm:      adminauth.HashArgon2id,
		BcryptRounds:   4,
		Argon2MemoryKB: 8 * 1024,
		Argon2Time:     1,
		Argon2Threads:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := flint.New(flint.Config{BasePath: "/admin"}, flint.BaseModules(
		flint.WithIndependentAuth(adminauth.Config{PasswordHasher: argonHasher}),
		flint.WithAccess(access.Config{Administrators: true, SeedStarterRoles: true}),
	)...)
	opts := appearanceAppOptions(t, p, "argon_")
	opts.Env = opts.Env.With(map[string]string{
		"APP_URL":       recoveryOrigin,
		"BCRYPT_ROUNDS": "4",
	})
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()

	if err := p.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	defer p.Access().Stop()
	if err := p.Access().WaitReady(app.Context()); err != nil {
		t.Fatal(err)
	}

	// Provision owner with legacy $2y$ bcrypt hash.
	const email, pass = "argon-owner@example.test", "LegacyBcryptPass!2026"
	legacyBcrypt, err := hash.Hasher{Rounds: 4}.Make(pass)
	if err != nil {
		t.Fatal(err)
	}
	prefixedCtx := panelstore.WithPrefix(app.Context(), "argon_")
	if err := db.Table(panelstore.Table(prefixedCtx, panelstore.AdminAccounts)).
		On(db.From(prefixedCtx).Writer()).Insert(prefixedCtx, db.Values{
		"email": email, "password_hash": legacyBcrypt, "display_name": "Argon Owner",
	}); err != nil {
		t.Fatal(err)
	}
	app.Command("flint:admin:owner " + email).AssertSuccessful()
	p.Access().Stop()
	if err := p.Access().Start(app.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.Access().WaitReady(app.Context()); err != nil {
		t.Fatal(err)
	}

	// Verify starter roles were seeded by flint:admin:owner bootstrap path.
	ownerID, err := db.Table(panelstore.Table(prefixedCtx, panelstore.AdminAccounts)).
		WhereEq("email", email).Select("id").First[string](prefixedCtx)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := flint.WithPrincipal(app.Context(), flint.Principal{Namespace: "flint-admin", Subject: ownerID})
	catalog, err := p.Access().Read(ownerCtx)
	if err != nil || len(catalog.Roles) < 3 {
		t.Fatalf("expected starter roles to be seeded, got roles=%+v err=%v", catalog.Roles, err)
	}

	// Sign in via HTTP form -> must succeed and upgrade password_hash to $argon2id$v=19$.
	browser := app.Client.WithHeader("Accept", "text/html").WithHeader("Sec-Fetch-Site", "same-origin")
	loginPage := sendAdminCookieRequest(t, browser, http.MethodGet, "/admin/login", nil).AssertOK()
	cookie := flintWireCookie(t, loginPage)
	form := url.Values{
		"_token":   {loginPage.Request.Session().Token()},
		"email":    {email},
		"password": {pass},
	}
	if attempt := guestDocumentData(t, loginPage.Body).View.form("login").Hidden["attempt"]; attempt != "" {
		form.Set("attempt", attempt)
	}
	sendAdminCookieRequest(t, browser, http.MethodPost, "/admin/login", form, cookie).AssertRedirect("/admin")

	upgraded, err := db.Table(panelstore.Table(prefixedCtx, panelstore.AdminAccounts)).
		WhereEq("email", email).Select("password_hash").First[string](prefixedCtx)
	if err != nil || !strings.HasPrefix(upgraded, "$argon2id$v=19$m=8192,t=1,p=1$") {
		t.Fatalf("expected HTTP login to transparently rehash bcrypt -> argon2id, got %q (err=%v)", upgraded, err)
	}
}
