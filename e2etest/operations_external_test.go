package e2etest_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

const (
	externalBase   = "/teams/east/office"
	externalCenter = externalBase + "/operations"
	externalList   = externalCenter + "?list=1"
	externalDetail = externalBase + "/reports?item=17"
)

type externalJobs struct {
	actor            flint.Principal
	tenant           reportTenant
	report, sync     operations.ExternalOperation
	hide, denyDetail bool
	unavailable      error
	reads, writes    int
	summaries, lists int
}

func (jobs *externalJobs) authorize(_ context.Context, actor operations.ExternalActor) error {
	if actor.Principal != (flint.Principal{Namespace: "staff", Subject: "private-owner"}) ||
		actor.Partition != "private-north" || jobs.hide {
		return resource.ErrForbidden
	}
	return nil
}

func (jobs *externalJobs) reports() operations.ExternalSource {
	return operations.ExternalSource{
		ID: "reports", Authorize: jobs.authorize,
		List: func(_ context.Context, _ operations.ExternalActor, q operations.ExternalQuery) (operations.ExternalPage, error) {
			page := operations.ExternalPage{}
			if jobs.report.Status == operations.Queued {
				page.Active = 1
			}
			if q.Limit == 0 {
				jobs.summaries++
				return page, nil
			}
			jobs.lists++
			if q.Includes(jobs.report.CreatedAt, jobs.report.ID) {
				page.Items = append(page.Items, jobs.report)
			}
			for i := 24; i > 0 && len(page.Items) < q.Limit; i-- {
				item := operations.ExternalOperation{
					ID: fmt.Sprintf("prior-%02d", i), Title: fmt.Sprintf("Report %d", i),
					Status: operations.Ready, CreatedAt: jobs.report.CreatedAt.Add(-time.Hour),
				}
				if q.Includes(item.CreatedAt, item.ID) {
					page.Items = append(page.Items, item)
				}
			}
			return page, nil
		},
		Read: func(context.Context, operations.ExternalActor, string) (operations.ExternalOperation, error) {
			jobs.reads++
			return jobs.report, nil
		},
		Cancel: func(ctx context.Context, actor operations.ExternalActor, id string) error {
			if jobs.authorize(ctx, actor) != nil || id != jobs.report.ID || !jobs.report.CanCancel {
				return resource.ErrForbidden
			}
			jobs.writes++
			jobs.report.Status, jobs.report.CanCancel = operations.Failed, false
			return nil
		},
	}
}

func (jobs *externalJobs) synchronization() operations.ExternalSource {
	return operations.ExternalSource{
		ID: "sync", Authorize: jobs.authorize,
		List: func(_ context.Context, _ operations.ExternalActor, q operations.ExternalQuery) (operations.ExternalPage, error) {
			page := operations.ExternalPage{Unread: 1}
			if jobs.sync.Status == operations.Queued {
				page.Active, page.Unread = 1, 0
			}
			if q.Limit > 0 && q.Includes(jobs.sync.CreatedAt, jobs.sync.ID) {
				page.Items = []operations.ExternalOperation{jobs.sync}
			}
			return page, jobs.unavailable
		},
		Read: func(context.Context, operations.ExternalActor, string) (operations.ExternalOperation, error) {
			jobs.reads++
			return jobs.sync, jobs.unavailable
		},
		Retry: func(ctx context.Context, actor operations.ExternalActor, id string) error {
			if jobs.authorize(ctx, actor) != nil || id != jobs.sync.ID || jobs.sync.Status != operations.Failed {
				return resource.ErrForbidden
			}
			jobs.writes++
			jobs.sync.Status, jobs.sync.Unread = operations.Queued, false
			return nil
		},
	}
}

func externalCenterFixture(t *testing.T) (*laraveltest.Client, *flint.Panel, *externalJobs) {
	t.Helper()
	total := 19
	jobs := &externalJobs{
		actor: flint.Principal{Namespace: "staff", Subject: "private-owner"}, tenant: reportTenant{current: "private-north"},
		report: operations.ExternalOperation{
			ID: "private-reference", Title: "Queued report", Titles: map[string]string{"ru": "Отчёт"},
			Status: operations.Queued, CreatedAt: time.Unix(1700000000, 7), Processed: 4, Total: &total,
			DetailURL: externalDetail, CanCancel: true,
		},
		sync: operations.ExternalOperation{
			ID: "private-reference", Title: "Remote sync", Status: operations.Failed, Unread: true,
			CreatedAt: time.Unix(1700000000, 7), DetailURL: externalBase + "2/sync", CanRetry: true,
		},
	}
	cfg := flint.Config{
		BasePath: externalBase, Authorize: func(context.Context, flint.Principal) error { return nil },
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) { return jobs.actor, true, nil },
	}
	reports := (flint.Route{
		Method: http.MethodGet, Path: "/reports", Page: flint.InfoPage,
		Authorize: func(*web.Request) error {
			if jobs.denyDetail {
				return resource.ErrForbidden
			}
			return nil
		},
	}).WithNavigation(flint.Navigation{ID: "host.reports", Title: "Reports", Hidden: true})
	p := flint.New(cfg, flint.Dashboard(), flint.Module{ID: "host.reports", Routes: []flint.Route{reports}},
		operations.Module(operations.Config{
			Connection: "database", Scope: &jobs.tenant,
			ExternalSources: []operations.ExternalSource{jobs.synchronization(), jobs.reports()},
		}))
	app := appearanceAppOptions(t, p, "personal_")
	// Keep intentionally oversized previous URLs out of Laravel's 4 KB session cookie.
	app.Env = app.Env.With(map[string]string{"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "memory"})
	app.Configure = func(c *config.Config, _ *config.Env) {
		c.Filesystems.Disks["local"] = config.LocalDisk{Root: t.TempDir()}
	}
	c := laraveltest.New(t, app)
	c.Command("migrate --force").AssertSuccessful()
	return c, p, jobs
}

// The live panel supplies the authenticated owner, authorized destinations,
// scope header, sealed route parameters and shared Inertia props together.
func TestExternalOperationCenterHTTP(t *testing.T) {
	c, p, jobs := externalCenterFixture(t)
	c.Get(externalBase).AssertOK().AssertInertia("Flint/Dashboard").
		AssertProp("operationCenter.active", 1).AssertProp("operationCenter.unread", 1)
	page := c.Get(externalCenter).AssertOK().AssertInertia("Flint/Operations")
	scope := page.Prop[string]("operations.scope")
	page.AssertProp("operationCenter.scope", scope).AssertProp("operations.active", 1).
		AssertProp("operations.items.0.detailUrl", externalDetail).AssertProp("operations.items.1.title", "Remote sync")
	if jobs.summaries != 1 || jobs.lists != 1 || scope == "" {
		t.Fatalf("counts-only reads %d, list reads %d, scope %q", jobs.summaries, jobs.lists, scope)
	}
	first := page.Prop[string]("operations.items.0.id")
	second := page.Prop[string]("operations.items.1.id")
	cancel := page.Prop[string]("operations.items.0.cancelUrl")
	retry := page.Prop[string]("operations.items.1.retryUrl")
	next := page.Prop[string]("operations.next")
	if first == second || first == "" || second == "" || !strings.HasPrefix(next, externalList+"&after=") ||
		!strings.HasPrefix(cancel, externalCenter+"/") || !strings.HasSuffix(retry, "/retry") {
		t.Fatal("missing or colliding source handles")
	}
	poll := c.WithHeader(operationScopeHeader, scope)
	response := poll.GetJSON(externalList).AssertOK().AssertDontSee("private-").
		AssertJSONPath("items.0.id", first).AssertJSONPath("items.1.id", second).
		AssertJSONPath("items.0.kind", "external").AssertJSONPath("items.0.titles.ru", "Отчёт").
		AssertJSONPath("items.0.processed", 4).AssertJSONPath("items.0.total", 19).
		AssertJSONPath("items.0.resource", "").AssertJSONPath("items.0.format", "").
		AssertJSONPath("items.0.attempt", 0).AssertJSONPath("items.0.rows", 0).AssertJSONPath("items.0.skipped", 0).
		AssertJSONMissingPath("items.1.detailUrl").AssertJSONMissingPath("items.1.total").AssertJSONMissingPath("partial")
	for _, key := range []string{
		"readUrl", "stopUrl", "dismissUrl", "reportUrl", "downloadUrl", "previewUrl", "applyUrl", "remapUrl",
	} {
		response.AssertJSONMissingPath("items.0." + key).AssertJSONMissingPath("items.1." + key)
	}
	poll.GetJSON(next).AssertOK().AssertJSONPath("items.0.title", "Report 1").
		AssertJSONPath("active", 1).AssertJSONPath("unread", 1).AssertJSONMissingPath("next")
	ctx := flint.WithPrincipal(c.Context(), jobs.actor)
	native, err := p.Operations().List(ctx, operations.Query{})
	if err != nil || len(native.Items) != 0 || native.Active != 0 || native.Unread != 0 {
		t.Fatalf("external jobs leaked into native facade: %+v %v", native, err)
	}
	if _, err = p.Operations().Read(ctx, first); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("external display ID reached native read: %v", err)
	}
	checkExternalRefusals(t, c, jobs, first, cancel, retry, next)
	poll.PostJSON(cancel, struct{}{}).AssertOK().AssertExactJSON(map[string]bool{"ok": true})
	poll.PostJSON(cancel, struct{}{}).AssertStatus(http.StatusConflict)
	poll.PostJSON(retry, struct{}{}).AssertOK().AssertExactJSON(map[string]bool{"ok": true})
	poll.PostJSON(retry, struct{}{}).AssertStatus(http.StatusConflict)
	poll.GetJSON(externalList).AssertOK().AssertJSONPath("active", 1).AssertJSONPath("unread", 0).
		AssertJSONPath("items.0.status", "failed").AssertJSONMissingPath("items.0.cancelUrl").
		AssertJSONPath("items.1.status", "queued").AssertJSONMissingPath("items.1.retryUrl")
	if jobs.writes != 2 || jobs.report.Status != operations.Failed || jobs.sync.Status != operations.Queued {
		t.Fatalf("unexpected host state: %+v", jobs)
	}
	assertConnectionCount(t, ctx, "personal_operations", 0)
}

func checkExternalRefusals(t *testing.T, c *laraveltest.Client, jobs *externalJobs, id, cancel, retry, next string) {
	t.Helper()
	body := struct{}{}
	c.WithHeader(operationScopeHeader, "stale").PostJSON(cancel, body).AssertStatus(http.StatusForbidden)
	c.PostJSON(cancel, map[string]string{"actor": "private-owner"}).AssertStatus(http.StatusBadRequest)
	c.PostJSON(strings.TrimSuffix(cancel, "/cancel")+"/retry", body).AssertStatus(http.StatusNotFound)
	c.PostJSON(externalCenter+"/"+id+"/cancel", body).AssertStatus(http.StatusNotFound)
	for _, path := range []string{"/read", "/dismiss", "/stop"} {
		c.PostJSON(externalCenter+"/"+id+path, body).AssertStatus(http.StatusNotFound)
	}
	if status := c.GetJSON(cancel).Status; status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Fatalf("GET cancel: %d", status)
	}
	c.GetJSON(next + "x").AssertStatus(http.StatusUnprocessableEntity)
	c.GetJSON(next + "&after=other").AssertStatus(http.StatusUnprocessableEntity)
	for _, size := range []int{1537, 2049, 4097} {
		c.GetJSON(externalList + "&after=" + strings.Repeat("X", size)).AssertStatus(http.StatusUnprocessableEntity)
	}
	jobs.actor.Subject = "other"
	c.GetJSON(next).AssertStatus(http.StatusUnprocessableEntity)
	c.PostJSON(cancel, body).AssertStatus(http.StatusNotFound)
	jobs.actor.Subject, jobs.tenant.current = "private-owner", "other"
	c.GetJSON(next).AssertStatus(http.StatusUnprocessableEntity)
	c.PostJSON(retry, body).AssertStatus(http.StatusNotFound)
	jobs.tenant.current, jobs.hide = "private-north", true
	c.GetJSON(externalList).AssertOK().AssertJSONPath("items", []any{}).AssertJSONPath("active", 0).
		AssertJSONPath("unread", 0).AssertJSONMissingPath("partial")
	c.PostJSON(retry, body).AssertStatus(http.StatusForbidden)
	if jobs.reads != 0 || jobs.writes != 0 {
		t.Fatalf("invalid requests reached host reads=%d writes=%d", jobs.reads, jobs.writes)
	}
	jobs.hide = false
	c.Get(externalDetail).AssertOK()
	jobs.denyDetail = true
	c.GetJSON(externalList).AssertOK().AssertJSONMissingPath("items.0.detailUrl").AssertJSONPath("active", 1)
	c.GetJSON(externalDetail).AssertStatus(http.StatusForbidden)
	jobs.unavailable = errors.New("private upstream error")
	c.Get(externalBase).AssertOK().AssertInertia("Flint/Dashboard").AssertProp("operationCenter.partial", true)
	c.Get(externalCenter).AssertOK().AssertInertia("Flint/Operations").
		AssertProp("operations.partial", true).AssertProp("operationCenter.partial", true)
	c.GetJSON(externalList).AssertOK().AssertJSONPath("partial", true).AssertJSONPath("unread", 0).
		AssertJSONPath("active", 1).AssertJSONMissingPath("next").AssertDontSee("private upstream error")
	c.PostJSON(retry, body).AssertStatus(http.StatusServiceUnavailable).AssertDontSee("private upstream error")
	jobs.unavailable, jobs.report.CanCancel = nil, false
	c.PostJSON(cancel, body).AssertStatus(http.StatusForbidden)
	c.GetJSON(externalList).AssertOK().AssertJSONMissingPath("partial").AssertJSONMissingPath("items.0.cancelUrl")
	if jobs.writes != 0 {
		t.Fatal("a denied action changed host state")
	}
	jobs.report.CanCancel = true
}
