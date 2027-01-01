package e2etest_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
)

type restartCommandHost struct {
	actor      flint.Principal
	scope      string
	revoked    bool
	applyCalls int
}

func startCommandApp(t *testing.T, env map[string]string) (*restartCommandHost, *laraveltest.Client) {
	t.Helper()
	h := &restartCommandHost{actor: flint.Principal{Namespace: "staff", Subject: "42"}, scope: "team-7"}
	cfg := panelConfig()
	cfg.ResolvePrincipal = func(*web.Request) (flint.Principal, bool, error) { return h.actor, true, nil }
	panel := flint.New(cfg, flint.Module{ID: "host.commands", Routes: []flint.Route{
		flint.Post("/commands/{target}/preview", h.preview),
		flint.Post("/commands/{target}/apply", h.apply),
		flint.Get("/commands/{target}/lookup", h.lookup),
	}})
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel}, Drivers: []db.Driver{sqlite.Driver},
	}, laraveltest.Env(env))
	return h, app
}

// Each target here identifies one fixed host command and its input.
func (h *restartCommandHost) authorize(r *web.Request) (string, bool) {
	actor, ok := flint.PrincipalFrom(r.Context())
	target := r.PathValue("target")
	return actor.Namespace + ":" + actor.Subject, ok && !h.revoked && (target == "invite-7" || target == "remove-9")
}

func (h *restartCommandHost) version(actor, target string) string {
	state := fmt.Sprintf("%q %q %q rev-1", actor, h.scope, target)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(state)))
}

func (h *restartCommandHost) preview(r *web.Request) *web.Response {
	actor, ok := h.authorize(r)
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	target := r.PathValue("target")
	return web.JSON(map[string]string{"version": h.version(actor, target), "summary": target})
}

func (h *restartCommandHost) apply(r *web.Request) *web.Response {
	h.applyCalls++
	actor, ok := h.authorize(r)
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	in, err := r.Bind[struct {
		RequestID string `json:"requestId"`
		Version   string `json:"version"`
	}]()
	if err != nil || in.RequestID == "" {
		return web.Abort(http.StatusBadRequest)
	}
	target := r.PathValue("target")
	if in.Version != h.version(actor, target) {
		return web.Abort(http.StatusConflict)
	}
	status := "unknown"
	if target == "invite-7" {
		status = "committed"
	}
	err = db.Transaction(r.Context(), func(tx context.Context) error {
		if err := db.Table("host_command_attempts").Insert(tx, db.Values{
			"request_id": in.RequestID, "actor": actor, "scope": h.scope,
			"target": target, "version": in.Version, "status": status,
		}); err != nil {
			return err
		}
		if target == "invite-7" {
			return db.Table("host_invitations").Insert(tx, db.Values{"request_id": in.RequestID, "email": "new@example.test"})
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	if status == "unknown" {
		// The provider may have acted. There is no durable proof either way.
		return web.Abort(http.StatusServiceUnavailable)
	}
	return web.JSON(map[string]bool{"applied": true})
}

func (h *restartCommandHost) lookup(r *web.Request) *web.Response {
	actor, ok := h.authorize(r)
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	query := r.URL.Query()
	receipts, err := db.Table("host_command_attempts").WhereEq("request_id", query.Get("requestId")).
		WhereEq("actor", actor).WhereEq("scope", h.scope).WhereEq("target", r.PathValue("target")).
		Select("version", "status").Get[struct{ Version, Status string }](db.Writer(r.Context()))
	if err != nil {
		return web.Fail(err)
	}
	if len(receipts) == 0 {
		return web.Abort(http.StatusNotFound)
	}
	if receipts[0].Version != query.Get("version") {
		return web.Abort(http.StatusConflict)
	}
	return web.JSON(map[string]string{"status": receipts[0].Status})
}

func loseCommandResponse(t *testing.T, app *laraveltest.Client, target, id string) string {
	t.Helper()
	base := "/admin/commands/" + target
	plan := app.PostJSON(base+"/preview", nil).AssertOK().JSON[map[string]string]()
	_ = app.PostJSON(base+"/apply", map[string]string{"version": plan["version"], "requestId": id})
	return base + "/lookup?" + url.Values{"requestId": {id}, "version": {plan["version"]}}.Encode()
}

func TestCommandReconciliationSurvivesRestart(t *testing.T) {
	env := map[string]string{
		"APP_KEY":      crypt.GenerateKey(crypt.AES256CBC),
		"DATABASE_URL": "sqlite:" + filepath.Join(t.TempDir(), "reconcile.sqlite"),
	}
	const inviteID, removalID = "0123456789abcdef0123456789abcdef", "abcdef0123456789abcdef0123456789"
	var invitation, removal string
	// laraveltest.New registers App.Close on the subtest. Only the two client
	// references and the database configuration cross the application boundary.
	if !t.Run("apply", func(t *testing.T) {
		h, app := startCommandApp(t, env)
		execConnectionFixture(t, app.Context(),
			`CREATE TABLE host_command_attempts (request_id TEXT PRIMARY KEY, actor TEXT, scope TEXT,
				target TEXT, version TEXT, status TEXT)`,
			"CREATE TABLE host_invitations (request_id TEXT PRIMARY KEY, email TEXT)")
		invitation = loseCommandResponse(t, app, "invite-7", inviteID)
		removal = loseCommandResponse(t, app, "remove-9", removalID)
		app.AssertDatabaseHas("host_invitations", db.Values{"request_id": inviteID, "email": "new@example.test"})
		app.AssertDatabaseHas("host_command_attempts", db.Values{"request_id": removalID, "status": "unknown"})
		if h.applyCalls != 2 {
			t.Fatalf("expected two initial applies, got %d", h.applyCalls)
		}
	}) {
		return
	}

	h, app := startCommandApp(t, env)
	app.AssertDatabaseHas("host_invitations", db.Values{"request_id": inviteID, "email": "new@example.test"})
	app.GetJSON(invitation).AssertOK().AssertExactJSON(map[string]string{"status": "committed"})
	app.GetJSON(invitation + "-stale").AssertConflict().AssertDontSee("committed")
	for _, path := range []string{invitation, removal} {
		h.actor.Subject = "43"
		app.GetJSON(path).AssertNotFound().AssertDontSee("committed")
		h.actor.Subject, h.scope = "42", "team-8"
		app.GetJSON(path).AssertNotFound().AssertDontSee("committed")
		h.scope, h.revoked = "team-7", true
		app.GetJSON(path).AssertForbidden().AssertDontSee("committed")
		h.revoked = false
	}
	for range 2 {
		app.GetJSON(removal).AssertOK().AssertExactJSON(map[string]string{"status": "unknown"})
	}
	app.AssertDatabaseCount("host_invitations", 1).AssertDatabaseCount("host_command_attempts", 2)
	app.AssertDatabaseHas("host_command_attempts", db.Values{"request_id": removalID, "status": "unknown"})
	if h.applyCalls != 0 {
		t.Fatalf("the replacement app executed %d commands during reconciliation", h.applyCalls)
	}
}
