package e2etest_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
)

// Only the request key crosses the queue boundary. The host owns the durable
// inputs and can reject a stale job without needing the original HTTP session.
type collectionArchiveJob struct {
	RequestID string `json:"requestId"`
}

type archiveRequest struct {
	Actor   string
	Version string
	Target  string
	Status  string
}

func archiveVersion(ctx context.Context, actor string) (string, error) {
	grant, err := db.Table("archive_grants").WhereEq("actor", actor).First[struct {
		Enabled bool
		Version string
	}](ctx)
	if err != nil {
		return "", err
	}
	if !grant.Enabled {
		return "", resource.ErrForbidden
	}
	return grant.Version, nil
}

func (j collectionArchiveJob) Handle(ctx context.Context) error {
	return db.Transaction(ctx, func(tx context.Context) error {
		requests := db.Table("archive_requests").WhereEq("id", j.RequestID)
		req, err := requests.Select("actor", "version", "target", "status").First[archiveRequest](tx)
		if err != nil {
			return err
		}
		if req.Status != "queued" {
			return nil
		}
		version, err := archiveVersion(tx, req.Actor)
		if err != nil && !errors.Is(err, resource.ErrForbidden) {
			return err
		}
		status := "rejected"
		if err == nil && version == req.Version {
			n, updateErr := db.Table("list_entries").WhereEq("id", req.Target).WhereEq("team", "staff").WhereEq("active", true).
				Update(tx, db.Values{"active": false})
			if updateErr != nil {
				return updateErr
			}
			if n == 1 {
				status = "completed"
			}
		}
		_, err = requests.Update(tx, db.Values{"status": status})
		return err
	})
}

func archiveActor(ctx context.Context) (string, error) {
	p, ok := flint.PrincipalFrom(ctx)
	if !ok {
		return "", resource.ErrForbidden
	}
	return p.Namespace + "/" + p.Subject, nil
}

func queueCollectionArchive(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
	actor, err := archiveActor(ctx)
	if err != nil {
		return flint.ActionEffect{}, err
	}
	ids, err := readSelection(ctx, in)
	if err != nil {
		return flint.ActionEffect{}, err
	}
	if len(ids) != 1 {
		return flint.ActionEffect{}, flint.ErrPlanChanged
	}
	err = db.Transaction(ctx, func(tx context.Context) error {
		version, err := archiveVersion(tx, actor)
		if err != nil {
			return err
		}
		if version != in.PlanVersion {
			return flint.ErrPlanChanged
		}
		if err = db.Table("archive_requests").Insert(tx, db.Values{
			"id": in.RequestID, "actor": actor, "version": in.PlanVersion, "target": ids[0], "status": "queued",
		}); err != nil {
			return err
		}
		_, err = queue.Dispatch(tx, collectionArchiveJob{RequestID: in.RequestID})
		return err
	})
	if err != nil {
		return flint.ActionEffect{}, err
	}
	return flint.ActionEffect{Notice: "Queued"}, nil
}

func collectionQueueClient(t *testing.T) *laraveltest.Client {
	t.Helper()
	res := collectionOrders(flint.CollectionAction{
		Key: "archive", Label: "Archive", Selection: []flint.SelectionMode{flint.SelectedRows},
		Authorize: func(ctx context.Context) error {
			actor, err := archiveActor(ctx)
			if err != nil {
				return err
			}
			_, err = archiveVersion(ctx, actor)
			return err
		},
		Plan: func(ctx context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
			actor, err := archiveActor(ctx)
			if err != nil {
				return flint.ActionPlan{}, err
			}
			version, err := archiveVersion(ctx, actor)
			return flint.ActionPlan{CanApply: in.Selection.Count() == 1, Version: version, Summary: "Archive one order"}, err
		},
		Apply: queueCollectionArchive,
	})
	cfg := panelConfig()
	cfg.BasePath, cfg.ClientFS = "/office", nil
	panel := flint.New(cfg, flint.CRUD(flint.Model(res)))
	opts := appearanceAppOptions(t, panel, "cq_")
	opts.Env = opts.Env.With(map[string]string{"QUEUE_CONNECTION": "database"})
	opts.Migrations = []db.Migration{{Name: "2026_12_01_000000_queue", Run: queue.CreateTables}}
	opts.Jobs = []any{collectionArchiveJob{}}
	app := laraveltest.New(t, opts)
	app.Command("migrate --force").AssertSuccessful()
	execConnectionFixture(t, app.Context(),
		"CREATE TABLE list_entries (id INTEGER PRIMARY KEY, team TEXT, city INTEGER, name TEXT, active BOOLEAN)",
		"INSERT INTO list_entries VALUES (1,'staff',1,'First',true),(2,'staff',1,'Second',true)",
		"CREATE TABLE archive_grants (actor TEXT PRIMARY KEY, enabled BOOLEAN, version TEXT)",
		"INSERT INTO archive_grants VALUES ('test/operator',true,'v1')",
		"CREATE TABLE archive_requests (id TEXT PRIMARY KEY, actor TEXT, version TEXT, target TEXT, status TEXT)")
	return app
}

func TestCollectionActionQueue(t *testing.T) {
	t.Parallel()
	const revoke = "UPDATE archive_grants SET enabled=false"
	const change = "UPDATE archive_grants SET version='v2'"
	for _, tc := range []struct{ name, beforeApply, beforeWorker, status string }{
		{"success", "", "", "completed"},
		{"revoked before apply", revoke, "", ""},
		{"stale before apply", change, "", ""},
		{"revoked before worker", "", revoke, "rejected"},
		{"stale before worker", "", change, "rejected"},
		{"moved before worker", "", "UPDATE list_entries SET team='other' WHERE id=2", "rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := collectionQueueClient(t)
			ctx := app.Context()
			const path = collectionPath + "archive"
			token := app.Get(reviewList).AssertOK().Prop[string]("collectionActions.0.context")
			selection := selectedRows(token, []string{"2"})
			plan := app.PostJSON(path, map[string]any{"phase": "plan", "selection": selection}).
				AssertOK().AssertJSONPath("canApply", true).JSON[collectionPreview]()
			assertArchiveCounts(t, ctx, 0, 0, 0)
			payload := plan.apply()
			payload["selection"] = selection
			if tc.beforeApply != "" {
				execConnectionFixture(t, ctx, tc.beforeApply)
				if tc.beforeApply == revoke {
					app.PostJSON(path, payload).AssertForbidden()
				} else {
					app.PostJSON(path, payload).AssertConflict()
				}
				assertArchiveCounts(t, ctx, 0, 0, 0)
				return
			}
			app.PostJSON(path, payload).AssertOK().AssertJSONPath("effect.notice", "Queued")
			assertArchiveCounts(t, ctx, 1, 1, 0)
			if tc.beforeWorker != "" {
				execConnectionFixture(t, ctx, tc.beforeWorker)
			}
			app.Command("queue:work --stop-when-empty --max-jobs=1").AssertSuccessful()
			archived := 0
			if tc.status == "completed" {
				archived = 1
			}
			assertArchiveCounts(t, ctx, 0, 1, archived)
			n, err := db.Table("archive_requests").WhereEq("id", plan.RequestID).WhereEq("actor", "test/operator").
				WhereEq("target", "2").WhereEq("version", "v1").WhereEq("status", tc.status).Count(ctx)
			if err != nil || n != 1 {
				t.Fatalf("request missing expected inputs or status %s: %v", tc.status, err)
			}
			if n, err = db.Table("list_entries").WhereEq("id", 2).WhereEq("active", false).Count(ctx); err != nil || n != archived {
				t.Fatalf("target archived %d, want %d: %v", n, archived, err)
			}
		})
	}
}

func assertArchiveCounts(t *testing.T, ctx context.Context, jobs, requests, archived int) {
	t.Helper()
	for _, check := range []struct {
		name  string
		query *db.Query
		want  int
	}{
		{"jobs", db.Table("jobs"), jobs},
		{"archive_requests", db.Table("archive_requests"), requests},
		{"archived", db.Table("list_entries").WhereEq("active", false), archived},
		{"failed_jobs", db.Table("failed_jobs"), 0},
	} {
		if n, err := check.query.Count(ctx); err != nil || n != check.want {
			t.Fatalf("%s: got %d want %d: %v", check.name, n, check.want, err)
		}
	}
}
