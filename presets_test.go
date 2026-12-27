package flint_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/inspector"
	"github.com/gratiflow/flint-go/monitor"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/telemetry"
)

func moduleIDs(modules []flint.Module) []string {
	ids := make([]string, 0, len(modules))
	for _, m := range modules {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestBaseAndFullModulesPresets(t *testing.T) {
	t.Parallel()

	base := flint.BaseModules()
	ids := moduleIDs(base)
	for _, want := range []string{
		"flint.dashboard", "flint.crud", "flint.sidebar", "flint.breadcrumbs", "flint.search",
		"flint.settings", "flint.theme", "flint.locale", "flint.workspace",
		"flint.appearance", "flint.version", "flint.inbox",
	} {
		if !slices.Contains(ids, want) {
			t.Errorf("BaseModules() missing %q (got %v)", want, ids)
		}
	}

	optOut := flint.BaseModules(
		nil,
		flint.WithoutCRUD(),
		flint.WithoutSettings(),
		flint.WithoutPersonalTheme(),
		flint.WithoutLocale(),
		flint.WithoutWorkspace(),
		flint.WithoutAppearance(),
		flint.WithoutVersion(),
		flint.WithoutInbox(),
		flint.WithoutRolePreview(),
		flint.WithoutStarterRoles(),
	)
	optIDs := moduleIDs(optOut)
	for _, excluded := range []string{
		"flint.crud", "flint.settings", "flint.theme", "flint.locale",
		"flint.workspace", "flint.appearance", "flint.version", "flint.inbox", "flint.role-preview",
	} {
		if slices.Contains(optIDs, excluded) {
			t.Errorf("BaseModules(Without*) unexpectedly contains %q", excluded)
		}
	}

	indep := flint.BaseModules(
		flint.WithIndependentAuth(adminauth.Config{}),
		flint.WithAccess(access.Config{SeedStarterRoles: true}),
		flint.WithAppearancePolicy(func(context.Context, flint.Principal) error { return nil }),
		flint.WithLocale(flint.LocaleOptions{Default: "en"}),
		flint.WithWorkspace(flint.WorkspaceOptions{DashboardWidths: true}),
		flint.WithInbox(inbox.Options{}),
		flint.WithModules(flint.Module{ID: "app.extra"}),
		flint.WithoutStarterRoles(),
	)
	indepIDs := moduleIDs(indep)
	for _, want := range []string{"flint.independent-auth", "flint.access", "flint.role-preview", "app.extra"} {
		if !slices.Contains(indepIDs, want) {
			t.Errorf("BaseModules(With*) missing %q (got %v)", want, indepIDs)
		}
	}

	ind := flint.BaseModules(
		flint.WithIndependentAuth(),
		flint.WithSQLInspector(
			nil,
			flint.SQLInspectorSlowThreshold(50*time.Millisecond),
			flint.SQLInspectorDevelopment(true),
			flint.SQLInspectorAuthorize(func(*web.Request, inspector.Scope) inspector.Access {
				return inspector.Access{Max: inspector.Detailed}
			}),
		),
	)
	indIDs := moduleIDs(ind)
	for _, want := range []string{"flint.independent-auth", "flint.access", "flint.role-preview", "flint.sql-inspector"} {
		if !slices.Contains(indIDs, want) {
			t.Errorf("BaseModules(WithIndependentAuth, WithSQLInspector) missing %q (got %v)", want, indIDs)
		}
	}

	full := flint.FullModules(
		flint.WithIndependentAuth(adminauth.Config{}),
		flint.WithOperationsConfig(operations.Config{Connection: "database", Disk: "local", Retention: time.Hour}),
		flint.WithQueueMonitor(monitor.QueueOptions{Targets: []monitor.QueueTarget{{Title: "Jobs"}}}),
		flint.WithWorkflowMonitor(monitor.WorkflowConfig{Scenarios: map[string]monitor.WorkflowScenario{}}),
		flint.WithoutInvitations(),
	)
	fullIDs := moduleIDs(full)
	for _, want := range []string{"flint.operations", "flint.queues", "flint.workflows", "flint.monitoring"} {
		if !slices.Contains(fullIDs, want) {
			t.Errorf("FullModules() missing %q (got %v)", want, fullIDs)
		}
	}

	fullTrimmed := flint.FullModules(
		nil,
		flint.WithoutOperations(),
		flint.WithoutQueueMonitor(),
		flint.WithoutWorkflowMonitor(),
	)
	trimmedIDs := moduleIDs(fullTrimmed)
	for _, excluded := range []string{"flint.operations", "flint.queues", "flint.workflows", "flint.monitoring"} {
		if slices.Contains(trimmedIDs, excluded) {
			t.Errorf("FullModules(Without*) unexpectedly contains %q", excluded)
		}
	}
}

func TestRelocateNavigationOptions(t *testing.T) {
	t.Parallel()

	mod := flint.RelocateNavigation(
		"flint.admin-invitations",
		"app.ops",
		nil,
		flint.RelocateOrder(15),
		flint.RelocateIcon(flint.IconMail),
		flint.RelocateTitle("Invites"),
		flint.RelocateTitles(map[string]string{"ru": "Приглашения"}),
	)
	if mod.ID != "flint.nav-relocate.flint.admin-invitations" || len(mod.NavigationPatches) != 1 {
		t.Fatalf("unexpected RelocateNavigation module: %+v", mod)
	}
	p := mod.NavigationPatches[0]
	if p.Parent != "app.ops" || p.Order == nil || *p.Order != 15 ||
		p.Icon != flint.IconMail || p.Title != "Invites" || p.Titles["ru"] != "Приглашения" {
		t.Fatalf("unexpected NavigationPatch: %+v", p)
	}
}

func TestConfigureTrustedProxiesModes(t *testing.T) {
	t.Parallel()

	if err := flint.ConfigureTrustedProxies(nil, flint.ProxyConfig{Mode: flint.ProxyOff}); err == nil {
		t.Fatal("expected error for nil middleware")
	}

	var m laravel.Middleware
	if err := flint.ConfigureTrustedProxies(&m, flint.ProxyConfig{Mode: flint.ProxyMode(99)}); err == nil {
		t.Fatal("expected error for unsupported proxy mode")
	}

	if err := flint.ConfigureTrustedProxies(&m, flint.ProxyConfigFromEnv("", false)); err != nil {
		t.Fatalf("ProxyOff error: %v", err)
	}
	if len(m.TrustedProxies) != 0 || len(m.TrustedHeaders) != 0 {
		t.Fatalf("expected empty proxies and headers in ProxyOff, got %v / %v", m.TrustedProxies, m.TrustedHeaders)
	}

	explicitCfg := flint.ProxyConfigFromEnv("10.0.0.1, 10.0.0.2", false)
	headers := []string{"X-Forwarded-For", "X-Forwarded-Proto"}
	explicitCfg.TrustedHeaders = headers
	if err := flint.ConfigureTrustedProxies(&m, explicitCfg); err != nil {
		t.Fatalf("ProxyExplicit error: %v", err)
	}
	headers[0] = "mutated"
	if !slices.Equal(m.TrustedProxies, []string{"10.0.0.1", "10.0.0.2"}) {
		t.Fatalf("unexpected explicit proxies %v", m.TrustedProxies)
	}
	if !slices.Equal(m.TrustedHeaders, []string{"X-Forwarded-For", "X-Forwarded-Proto"}) {
		t.Fatalf("unexpected trusted headers %v", m.TrustedHeaders)
	}

	cfg := flint.ProxyConfigFromEnv("dokploy-traefik", true)
	cfg.TrustedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto"}
	cfg.Lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("172.18.0.5")}, nil
	}
	if err := flint.ConfigureTrustedProxies(&m, cfg); err != nil {
		t.Fatalf("ProxyDokploy success error: %v", err)
	}
	if !slices.Equal(m.TrustedProxies, []string{"172.18.0.5"}) {
		t.Fatalf("unexpected Dokploy proxy %v", m.TrustedProxies)
	}
	if !slices.Equal(m.TrustedHeaders, []string{"X-Forwarded-For", "X-Forwarded-Proto"}) {
		t.Fatalf("unexpected Dokploy trusted headers %v", m.TrustedHeaders)
	}

	if err := flint.ConfigureTrustedProxies(&m, flint.ProxyConfig{Mode: flint.ProxyOff}); err != nil {
		t.Fatalf("ProxyOff reset error: %v", err)
	}
	if len(m.TrustedProxies) != 0 || len(m.TrustedHeaders) != 0 {
		t.Fatalf("ProxyOff did not clear proxies/headers: %v / %v", m.TrustedProxies, m.TrustedHeaders)
	}

	// Non-fatal Dokploy DNS failure logs a warning and returns nil.
	cfgWarn := flint.ProxyConfig{
		Mode:              flint.ProxyDokploy,
		FailOnLookupError: false,
		Lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return nil, errors.New("dns down")
		},
	}
	if err := flint.ConfigureTrustedProxies(&m, cfgWarn); err != nil {
		t.Fatalf("expected nil on non-fatal Dokploy lookup error, got %v", err)
	}

	// Empty lookup result and non-private IP must fail when FailOnLookupError is true.
	for name, addrs := range map[string][]netip.Addr{
		"empty":  nil,
		"public": {netip.MustParseAddr("8.8.8.8")},
		"multi":  {netip.MustParseAddr("172.18.0.5"), netip.MustParseAddr("172.18.0.6")},
	} {
		cfgErr := flint.ProxyConfigFromEnv("dokploy-traefik", true)
		cfgErr.Lookup = func(context.Context, string, string) ([]netip.Addr, error) { return addrs, nil }
		if err := flint.ConfigureTrustedProxies(&m, cfgErr); err == nil {
			t.Errorf("expected error for Dokploy %s lookup result", name)
		}
	}

	cfgFail := flint.ProxyConfigFromEnv("dokploy-traefik", true)
	cfgFail.Lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return nil, errors.New("dns down")
	}
	if err := flint.ConfigureTrustedProxies(&m, cfgFail); err == nil {
		t.Fatal("expected error when FailOnLookupError is true")
	}
}

func TestDashboardWidgetRequiresVerifiedPrincipal(t *testing.T) {
	t.Parallel()

	called := false
	w := dashboard.Metric("secret", "Secret").Value(func(*web.Request) (string, error) {
		called = true
		return "42", nil
	})
	req := &web.Request{Request: httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin", nil)}
	_, err := w.Load(req)
	if !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("expected ErrForbidden without verified principal, got %v", err)
	}
	if called {
		t.Fatal("widget loader must not run without a verified principal")
	}
}

func TestNullObjectObserverAndAdminInvitationScenario(t *testing.T) {
	t.Parallel()

	obs := telemetry.NormalizeObserver(nil)
	var opts laravel.Options
	obs.Install(&opts)
	obs.Observe(context.Background(), telemetry.Event{Kind: "worker", Name: "default", Outcome: "ok"})

	scenario := monitor.AdminInvitationScenario()
	if scenario.Title == "" || len(scenario.Steps) == 0 {
		t.Fatalf("unexpected empty AdminInvitationScenario: %+v", scenario)
	}
}
