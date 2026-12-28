//nolint:testpackage // The database test verifies the private refresh service and retry migration.
package analytics

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
)

func TestReportSQL(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	for _, engine := range []struct {
		name   string
		driver db.Driver
	}{{"POSTGRES", postgres.Driver}, {"MYSQL", mysql.Driver}} {
		t.Run(engine.name, func(t *testing.T) {
			name := "FLINT_TEST_ANALYTICS_" + engine.name + "_URL"
			url := os.Getenv(name)
			if url == "" {
				t.Skip("set " + name + " to a dedicated disposable database")
			}
			t.Run("retry-migration", func(t *testing.T) {
				conn, err := db.Open(db.Config{URL: url}, engine.driver)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				checkRetryMigration(t, conn, "")
			})
			for _, client := range []flint.Client{flint.React, flint.Vue} {
				t.Run(string(client), func(t *testing.T) {
					cfg := testConfig(readerFunc(func(_ context.Context, q GA4Query) (GA4Report, error) { return sample(q), nil }))
					id := "site-" + strings.ToLower(rand.Text())
					cfg.Sites[0].ID = id
					p := fakeGoogle(t)
					group := twoSites(t)
					cfg.Google, cfg.CanManage = group.Google, group.CanManage
					agency := group.Sites[1]
					agency.ID = "b-" + id
					cfg.Sites = append(cfg.Sites, agency)
					cfg.CanView = func(_ *web.Request, site string) bool { return site == id }
					opts := options(t.TempDir(), crypt.GenerateKey(crypt.AES256CBC), client, cfg)
					opts.Drivers = append(opts.Drivers, engine.driver)
					opts.Env = opts.Env.With(map[string]string{"DATABASE_URL": url})
					app := laraveltest.New(t, opts)
					app.Command("migrate --force").AssertSuccessful()
					app.Command("migrate --force").AssertSuccessful()
					ctx := app.Context()
					b := laravel.ServicesOf[*service](ctx).sites[0]
					runRefresh(t, ctx, b)
					app.Get("/office/analytics").AssertOK().AssertProp("analytics.report.views", 8)
					app.Get("/office/analytics?days=30").AssertOK().AssertProp("analytics.report.views", 24)
					publication(t, ctx, b)
					svc := laravel.ServicesOf[*service](ctx)
					authorized := activate(t, ctx, svc.sites[1], "12345", true)
					checkRotation(t, ctx, authorized)
					p.reportStatus.Store(429)
					runRefresh(t, ctx, authorized)
					if next, err := authorized.next(ctx); err != nil || next.Ticket != 0 || p.gaCalls.Load() != 5 {
						t.Fatal("missing quota delay", err, p.gaCalls.Load())
					}
					searchBinding := activate(t, ctx, svc.sites[2], searchID, false)
					runRefresh(t, ctx, searchBinding)
					report, failed, err := searchBinding.latest(ctx, month)
					if err != nil || failed || report == nil || report.Search.Totals.CTR != 0.19 {
						t.Fatal("SQL search", err)
					}
					app.Get("/office/analytics").AssertOK().AssertPropMissing("analytics.report")
				})
			}
		})
	}
}
