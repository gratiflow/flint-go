package flint_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/monitor"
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

	optOut := flint.BaseModules(flint.WithoutInbox(), flint.WithoutWorkspace(), flint.WithoutVersion(), flint.WithoutStarterRoles())
	optIDs := moduleIDs(optOut)
	for _, excluded := range []string{"flint.inbox", "flint.workspace", "flint.version"} {
		if slices.Contains(optIDs, excluded) {
			t.Errorf("BaseModules(Without*) unexpectedly contains %q", excluded)
		}
	}

	indep := flint.BaseModules(flint.WithIndependentAuth())
	indepIDs := moduleIDs(indep)
	for _, want := range []string{"flint.independent-auth", "flint.access", "flint.role-preview"} {
		if !slices.Contains(indepIDs, want) {
			t.Errorf("BaseModules(WithIndependentAuth()) missing %q (got %v)", want, indepIDs)
		}
	}

	ind := flint.BaseModules(flint.WithIndependentAuth(), flint.WithSQLInspector())
	indIDs := moduleIDs(ind)
	for _, want := range []string{"flint.independent-auth", "flint.access", "flint.role-preview", "flint.sql-inspector"} {
		if !slices.Contains(indIDs, want) {
			t.Errorf("BaseModules(WithIndependentAuth, WithSQLInspector) missing %q (got %v)", want, indIDs)
		}
	}

	full := flint.FullModules(flint.WithIndependentAuth())
	fullIDs := moduleIDs(full)
	for _, want := range []string{"flint.operations", "flint.queues", "flint.workflows", "flint.monitoring"} {
		if !slices.Contains(fullIDs, want) {
			t.Errorf("FullModules() missing %q (got %v)", want, fullIDs)
		}
	}
}

func TestConfigureTrustedProxiesModes(t *testing.T) {
	t.Parallel()

	var m laravel.Middleware
	if err := flint.ConfigureTrustedProxies(&m, flint.ProxyConfigFromEnv("", false)); err != nil {
		t.Fatalf("ProxyOff error: %v", err)
	}
	if len(m.Proxies) != 0 {
		t.Fatalf("expected empty proxies in ProxyOff, got %v", m.Proxies)
	}

	if err := flint.ConfigureTrustedProxies(&m, flint.ProxyConfigFromEnv("10.0.0.1, 10.0.0.2", false)); err != nil {
		t.Fatalf("ProxyExplicit error: %v", err)
	}
	if !slices.Equal(m.Proxies, []string{"10.0.0.1", "10.0.0.2"}) {
		t.Fatalf("unexpected explicit proxies %v", m.Proxies)
	}

	cfg := flint.ProxyConfigFromEnv("dokploy-traefik", true)
	cfg.Lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("172.18.0.5")}, nil
	}
	if err := flint.ConfigureTrustedProxies(&m, cfg); err != nil {
		t.Fatalf("ProxyDokploy success error: %v", err)
	}
	if !slices.Equal(m.Proxies, []string{"172.18.0.5"}) {
		t.Fatalf("unexpected Dokploy proxy %v", m.Proxies)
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
