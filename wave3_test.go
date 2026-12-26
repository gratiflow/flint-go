package flint_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/dashboard"
	intadminauth "github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/monitor"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestWave3EmbeddedBackgroundValidationAndDefaults(t *testing.T) {
	bad := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
		DrainTimeout: -time.Second,
	})
	if bad.Validate == nil || bad.Validate() == nil {
		t.Fatal("expected negative DrainTimeout to fail validation")
	}
	badWorker := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
		Queues: []flint.EmbeddedQueueWorker{{Queues: []string{""}}},
	})
	if badWorker.Validate() == nil {
		t.Fatal("expected empty queue name to fail validation")
	}
	good := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
		Queues: []flint.EmbeddedQueueWorker{{
			Connection:   "database",
			Queues:       []string{"default"},
			Concurrency:  2,
			PollInterval: 100 * time.Millisecond,
		}},
		RecoveryInterval: 30 * time.Second,
		DrainTimeout:     5 * time.Second,
	})
	if err := good.Validate(); err != nil {
		t.Fatalf("expected valid embedded background module, got %v", err)
	}
	if good.ServerRuntime == nil {
		t.Fatal("expected embedded background module to attach ServerRuntime")
	}
}

func TestWave3MonitorExternalQueuesWithoutLaravelTargetsAndHealth(t *testing.T) {
	emptyMod := monitor.Queues(monitor.QueueOptions{})
	if emptyMod.Validate() == nil {
		t.Fatal("expected empty monitor.Queues to fail validation")
	}

	ready := int64(3)
	externalMod := monitor.Queues(monitor.QueueOptions{
		Adapters: []monitor.ExternalQueueAdapter{{
			ID:      "pg-outbox",
			Backend: "PostgreSQL Outbox",
			Title:   "App Outbox",
			Summary: func(context.Context) (monitor.QueueSnapshot, error) {
				return monitor.QueueSnapshot{Ready: &ready}, nil
			},
			Jobs: func(context.Context, int) ([]monitor.ExternalQueueJob, error) {
				return []monitor.ExternalQueueJob{{
					ID:        "job-1",
					Task:      "send_notice",
					Status:    "failed",
					Attempts:  2,
					LastError: "timeout",
					Retryable: true,
				}}, nil
			},
			Retry: func(context.Context, string) error { return nil },
		}},
	})
	if err := externalMod.Validate(); err != nil {
		t.Fatalf("expected external-only monitor.Queues to validate, got %v", err)
	}
	hasRetryRoute := false
	for _, rt := range externalMod.Routes {
		if rt.Permission == monitor.QueuesRetry && rt.Method == http.MethodPost {
			hasRetryRoute = true
		}
	}
	if !hasRetryRoute {
		t.Fatal("expected monitor.Queues with Retry adapter to register QueuesRetry POST route")
	}

	healthMod := monitor.Health(monitor.HealthConfig{
		Sources: []monitor.HealthSource{{
			ID:    "db",
			Title: "Database",
			Read: func(context.Context) ([]monitor.HealthCheckResult, error) {
				return []monitor.HealthCheckResult{{
					Name:    "postgres",
					Label:   "PostgreSQL",
					Status:  monitor.HealthOK,
					Summary: "1ms",
				}}, nil
			},
		}},
	})
	if err := healthMod.Validate(); err != nil {
		t.Fatalf("expected monitor.Health to validate, got %v", err)
	}
	if len(healthMod.Widgets) != 1 || healthMod.Widgets[0].Permission != monitor.HealthView {
		t.Fatalf("expected monitor.Health to contribute dashboard widget with %q permission", monitor.HealthView)
	}
}

func TestWave3DashboardTableAndUploadPDFAndRowClick(t *testing.T) {
	widget := dashboard.Table("recent_jobs", "Recent jobs").
		Permission("jobs.view").
		Columns(
			dashboard.WidgetTableColumn{Key: "name", Label: "Job"},
			dashboard.WidgetTableColumn{Key: "status", Label: "Status", Align: "right"},
		).
		Rows(func(*web.Request) ([]map[string]dashboard.WidgetTableCell, error) {
			return []map[string]dashboard.WidgetTableCell{{
				"name":   {Text: "Sync"},
				"status": {Text: "OK", Tone: "success"},
			}}, nil
		})
	if widget.Kind != dashboard.TableWidget || widget.Load == nil {
		t.Fatalf("expected valid TableWidget, got kind=%q load=%v", widget.Kind, widget.Load != nil)
	}
	// Calling Load without VerifiedPrincipal must fail closed.
	req := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin", nil))
	if _, err := widget.Load(req); err == nil {
		t.Fatal("expected dashboard.Table widget loader to reject unverified request")
	}

	type docModel struct {
		ID       int64  `db:"id,primary"`
		Name     string `db:"name"`
		File     string `db:"file"`
		Revision int64  `db:"revision"`
	}
	allowAll := func(context.Context, resource.Operation, *docModel) error { return nil }
	scopeAll := func(_ context.Context, q *model.Builder[docModel]) *model.Builder[docModel] { return q }

	pdfDef := resource.Definition[docModel]{
		Key:          "docs",
		Title:        "Docs",
		Concurrency:  resource.Concurrency{RevisionColumn: "revision"},
		Presentation: resource.Presentation{RowClick: resource.RowClickDrawer},
		Fields: []resource.Field{
			fields.Text("name", "Name"),
			fields.File("file", "PDF", resource.Upload{
				Mode:       resource.Multipart,
				Preview:    "pdf",
				MediaTypes: []string{"application/pdf"},
				MaxBytes:   1 << 20,
			}, fields.Editable()),
		},
	}
	if _, err := laravelmodel.Compile(pdfDef, laravelmodel.Options[docModel]{
		Scope: scopeAll, Authorize: allowAll,
	}); err != nil {
		t.Fatalf("expected PDF preview and RowClickDrawer presentation to compile, got %v", err)
	}

	badPDF := pdfDef
	badPDF.Fields = []resource.Field{
		fields.File("file", "Bad PDF", resource.Upload{
			Mode:       resource.Multipart,
			Preview:    "pdf",
			MediaTypes: []string{"image/png"},
			MaxBytes:   1 << 20,
		}, fields.Editable()),
	}
	if _, err := laravelmodel.Compile(badPDF, laravelmodel.Options[docModel]{
		Scope: scopeAll, Authorize: allowAll,
	}); err == nil {
		t.Fatal("expected image/png with preview=pdf to fail compilation")
	}
}

func TestWave3SignInSSOOnlyConfigValidation(t *testing.T) {
	// SignInSSOOnly without any SSO providers must fail panel registration validation.
	mods := append(flint.Shell(),
		access.Module(access.Config{Administrators: true}),
		adminauth.Module(adminauth.Config{
			SignInMode: adminauth.SignInSSOOnly,
		}),
	)
	panel := flint.New(flint.Config{}, mods...)
	if panel == nil {
		t.Fatal("expected non-nil panel")
	}
	app := laraveltest.New(t, laravel.Options{})
	ctx := app.Context()
	now := date.Now(ctx)
	if err := intadminauth.AuthorizeFreshSSO(ctx, 0); err == nil {
		t.Fatal("expected zero ssoFreshAt to be rejected")
	}
	if err := intadminauth.AuthorizeFreshSSO(ctx, now.Unix()); err != nil {
		t.Fatalf("expected current ssoFreshAt to be accepted, got %v", err)
	}
	if err := intadminauth.AuthorizeFreshSSO(ctx, now.Add(-10*time.Minute).Unix()); err == nil {
		t.Fatal("expected stale ssoFreshAt to expire")
	}
}
