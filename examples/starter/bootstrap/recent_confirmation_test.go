package bootstrap //nolint:testpackage // The starter owns the route selection and environment option.

import (
	"net/http/httptest"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/operations"
)

func TestRecentConfirmationOptIn(t *testing.T) {
	t.Parallel()
	modules := []flint.Module{access.Module(), flint.CRUD(), operations.Module(operations.Config{}), demoGallery()}
	for _, raw := range []string{"", "0", "-1m", "15", "invalid", "15m"} {
		env := config.NewEnv(map[string]string{"FLINT_CONFIRMATION_WINDOW": raw})
		got := withRecentConfirmation(env, modules)
		if raw == "" {
			if len(got) != len(modules) || len(got[0].Middleware) != 0 {
				t.Fatal("empty configuration installed a guard or a setting")
			}
			continue
		}
		if len(got) != len(modules)+1 || (got[len(modules)].Validate() == nil) != (raw == "15m") {
			t.Fatalf("unexpected configuration result for %q", raw)
		}
		for _, m := range got[:3] {
			if len(m.Middleware) != 1 {
				t.Errorf("missing guard for %s", m.ID)
			}
		}
		for _, r := range got[3].Routes {
			if (len(r.Middleware) == 1) != (r.Path == "/ui-gallery/stock/apply") {
				t.Errorf("unexpected gallery guard for %s", r.Path)
			}
		}
	}
	for _, m := range modules {
		if len(m.Middleware) != 0 {
			t.Fatalf("opt-in changed shared module %s", m.ID)
		}
		for _, r := range m.Routes {
			if len(r.Middleware) != 0 {
				t.Fatalf("opt-in changed shared route %s", r.Path)
			}
		}
	}
}

func TestRecentConfirmationRouteSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method, route, action string
		guarded               bool
	}{
		{"GET", "/access", "", false},
		{"POST", "/access", "", true},
		{"DELETE", "/access/administrators/{administrator}", "", true},
		{"PATCH", "/access/administrators/{administrator}/name", "", false},
		{"POST", "/demo-orders/export", "", true},
		{"GET", "/demo-orders/export", "", false},
		{"POST", "/demo-orders/export/queue", "", true},
		{"GET", "/operations/{id}/download", "", true},
		{"HEAD", "/operations/{id}/download", "", true},
		{"GET", "/operations/{id}", "", false},
		{"POST", "/demo-orders/{id}/actions/{action}", "cancel", true},
		{"POST", "/demo-orders/{id}/actions/{action}", "process", false},
		{"POST", "/demo-orders/bulk-actions/{action}", "cancel", true},
		{"POST", "/demo-orders/bulk-actions/cancel", "", true},
		{"POST", "/demo-orders/bulk-actions/confirm", "", false},
		{"POST", "/demo-orders/collection-actions/{action}", "manifest", true},
		{"POST", "/demo-orders/collection-actions/manifest", "", true},
		{"POST", "/demo-orders/collection-actions/labels", "", false},
		{"POST", "/other/collection-actions/manifest", "", false},
	} {
		// The body and raw URL must never decide which action is protected.
		r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), tc.method, "/admin/access?action=cancel", nil))
		r.SetRoute(web.Route{URI: "/admin" + tc.route})
		if tc.action != "" {
			r.SetPathValue("action", tc.action)
		}
		if sensitiveRoute(r) != tc.guarded {
			t.Errorf("%s %s (%s), want guarded=%v", tc.method, tc.route, tc.action, tc.guarded)
		}
	}
}
