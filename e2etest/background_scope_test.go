package e2etest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

const operationScopeHeader = "X-Flint-Operation-Scope"

func TestBackgroundOperationScopePolling(t *testing.T) {
	h := operationFixture(t, nil, "", nil)
	op, err := h.panel.Operations().QueueExport(h.actor(), exportKey, operations.QueueExportRequest{
		IdempotencyKey: "poll", Request: operations.ExportRequest{Format: excel.CSV},
	})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/backoffice/operations?list=1"
	h.client.GetJSON(path).AssertOK().AssertJSONPath("items.0.id", op.ID).AssertJSONPath("active", 1)
	h.client.WithHeader(operationScopeHeader, "invalid").GetJSON(path).AssertStatus(http.StatusForbidden).
		AssertExactJSON(map[string]string{"code": "operation_scope_changed"})

	page := h.client.Get("/backoffice/operations").AssertOK().AssertInertia("Flint/Operations")
	scope := page.Prop[string]("operations.scope")
	page.AssertProp("operationCenter.scope", scope)
	poll := h.client.WithHeader(operationScopeHeader, scope)
	poll.GetJSON(path).AssertOK().AssertJSONPath("scope", scope).AssertJSONPath("items.0.id", op.ID)
	poll.GetJSON(path+"&after="+op.ID).AssertOK().AssertJSONPath("active", 1).AssertJSONPath("items", []any{})
}

func TestBackgroundOperationScopeStaleTab(t *testing.T) {
	const path = "/admin/operations?list=1"
	tenant := &reportTenant{current: "private-north"}
	subject := "private-account"
	revoked := false
	cfg := flint.Config{
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "staff", Subject: subject}, true, nil
		},
		Authorize: func(context.Context, flint.Principal) error {
			if revoked {
				return resource.ErrForbidden
			}
			return nil
		},
	}
	p := flint.New(cfg, flint.Dashboard(), operations.Module(operations.Config{Connection: "database", Scope: tenant}))
	app := appearanceAppOptions(t, p, "tabs_")
	app.Configure = func(c *config.Config, _ *config.Env) {
		c.Filesystems.Disks["local"] = config.LocalDisk{Root: t.TempDir()}
	}
	queries := 0
	app.QueryListener = func(_ context.Context, query db.ExecutedQuery) {
		if strings.Contains(query.SQL, "tabs_operations") {
			queries++
		}
	}
	c := laraveltest.New(t, app)
	c.Command("migrate --force").AssertSuccessful()
	scope := c.Get("/admin").AssertOK().AssertInertia("Flint/Dashboard").Prop[string]("operationCenter.scope")
	if scope == "" || strings.Contains(scope, "private-") {
		t.Fatal("expected an opaque operation scope")
	}
	c.Get("/admin/operations").AssertOK().AssertInertia("Flint/Operations").
		AssertProp("operationCenter.scope", scope).AssertProp("operations.scope", scope)
	queries = 0
	c.WithHeader(operationScopeHeader, scope).GetJSON(path).AssertOK().AssertJSONPath("scope", scope)
	if queries == 0 {
		t.Fatal("query listener missed the operation list")
	}

	reject := func(target string, values ...string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		req.Header.Set("Accept", "application/json")
		for _, value := range values {
			req.Header.Add(operationScopeHeader, value)
		}
		queries = 0
		c.Do(req).AssertStatus(http.StatusForbidden).AssertExactJSON(map[string]string{"code": "operation_scope_changed"})
		if queries != 0 {
			t.Fatalf("read operations before rejecting stale scope: %d queries", queries)
		}
	}
	reject(path, "")
	reject(path, scope, scope)
	subject = "other-account"
	reject(path, scope)
	subject = "private-account"
	tenant.current = "south"
	reject(path, scope)
	reject(path+"&after=cursor", scope)
	c.GetJSON(path).AssertOK()
	tenant.current = "private-north"
	c.WithHeader(operationScopeHeader, scope).GetJSON(path).AssertOK()
	revoked = true
	c.WithHeader(operationScopeHeader, scope).GetJSON(path).AssertStatus(http.StatusForbidden).AssertDontSee(scope)
}
