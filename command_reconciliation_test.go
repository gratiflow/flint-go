package flint_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/resource"
)

const (
	inviteTarget = "invite-team-7"
	removeTarget = "remove-member-9"
	commandID    = "0123456789abcdef0123456789abcdef"
)

type commandInput struct {
	RequestID string `json:"requestId"`
	Version   string `json:"version"`
	Email     string `json:"email"`
}

func (in commandInput) digest() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(in.Email)))
}

func (in commandInput) lookup(target string) string {
	query := url.Values{"requestId": {in.RequestID}, "version": {in.Version}}
	return "/commands/" + target + "/lookup?" + query.Encode()
}

type commandAttempt struct {
	Actor, Scope, Target, Version, Status string
	PayloadDigest                         string `db:"payload_digest"`
}

func (a commandAttempt) planVersion(revision int) string {
	state := fmt.Sprintf("%q %q %q %q %d", a.Actor, a.Scope, a.Target, a.PayloadDigest, revision)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(state)))
}

func (a commandAttempt) check(ref commandAttempt) error {
	if a.Actor != ref.Actor || a.Scope != ref.Scope || a.Target != ref.Target {
		return resource.ErrForbidden
	}
	// A lookup has only the reference. Every apply supplies a payload digest.
	if a.Version != ref.Version || (ref.PayloadDigest != "" && a.PayloadDigest != ref.PayloadDigest) {
		return flint.ErrPlanChanged
	}
	return nil
}

func TestCommandReconciliationBinding(t *testing.T) {
	original := commandAttempt{
		Actor: "staff:42", Scope: "team-7", Target: inviteTarget, PayloadDigest: "original",
	}
	original.Version = original.planVersion(1)
	if decoded, err := hex.DecodeString(original.Version); err != nil || len(decoded) != sha256.Size {
		t.Fatalf("expected an opaque digest, got %q", original.Version)
	}
	for _, tc := range []struct {
		name   string
		change func(*commandAttempt)
		want   error
	}{
		{"actor", func(a *commandAttempt) { a.Actor = "other:42" }, resource.ErrForbidden},
		{"scope", func(a *commandAttempt) { a.Scope = "team-8" }, resource.ErrForbidden},
		{"target", func(a *commandAttempt) { a.Target = removeTarget }, resource.ErrForbidden},
		{"payload", func(a *commandAttempt) { a.PayloadDigest = "altered" }, flint.ErrPlanChanged},
		{"revision", func(a *commandAttempt) { a.Version = a.planVersion(2) }, flint.ErrPlanChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := original
			tc.change(&changed)
			if err := original.check(changed); !errors.Is(err, tc.want) {
				t.Fatalf("changed binding returned %v, want %v", err, tc.want)
			}
			if changed.planVersion(1) == original.Version && changed.Version == original.Version {
				t.Fatal("consent survived a change to the preview")
			}
		})
	}
}

// The provider tracks dispatch separately from evidence available to reads.
type removalProvider struct {
	request                  commandInput
	removeCalls, lookupCalls int
	inFlight, offline        bool
}

func (p *removalProvider) remove(in commandInput) bool {
	p.removeCalls++
	p.request = in
	return !p.inFlight && !p.offline
}

func (p *removalProvider) lookup(id string) string {
	p.lookupCalls++
	switch {
	case p.offline || id != p.request.RequestID:
		return "unknown"
	case p.inFlight:
		return "pending"
	default:
		return "committed"
	}
}

// The host supplies the current session, tenant and policy independently of
// the request body. Only its own tables record attempts and effects.
type commandHost struct {
	actor                   flint.Principal
	scope                   string
	revoked, failBeforeSend bool
	revision, applyCalls    int
	provider                removalProvider
}

func (h *commandHost) authorize(next func(*web.Request, commandAttempt) *web.Response) web.Handler {
	return func(r *web.Request) *web.Response {
		actor, ok := flint.PrincipalFrom(r.Context())
		target := r.PathValue("target")
		if !ok || h.revoked || (target != inviteTarget && target != removeTarget) {
			return web.Abort(http.StatusForbidden)
		}
		return next(r, commandAttempt{Actor: actor.Namespace + ":" + actor.Subject, Scope: h.scope, Target: target})
	}
}

func (h *commandHost) preview(r *web.Request, a commandAttempt) *web.Response {
	in, err := r.Bind[commandInput]()
	if err != nil || in.Email == "" {
		return web.Abort(http.StatusBadRequest)
	}
	a.PayloadDigest = in.digest()
	summary := "Invite a member"
	if a.Target == removeTarget {
		summary = "Remove a member"
	}
	return web.JSON(map[string]string{"version": a.planVersion(h.revision), "summary": summary})
}

func loadCommandAttempt(ctx context.Context, id string) (commandAttempt, bool, error) {
	rows, err := db.Table("host_command_attempts").WhereEq("request_id", id).Get[commandAttempt](db.Writer(ctx))
	if err != nil || len(rows) == 0 {
		return commandAttempt{}, false, err
	}
	return rows[0], true, nil
}

func changeCommandStatus(ctx context.Context, id, from, to string) error {
	n, err := db.Table("host_command_attempts").WhereEq("request_id", id).WhereEq("status", from).
		Update(ctx, db.Values{"status": to})
	if err != nil {
		return err
	}
	if n != 1 {
		return flint.ErrPlanChanged
	}
	return nil
}

func (h *commandHost) reserve(ctx context.Context, a commandAttempt, in commandInput) (bool, error) {
	old, found, err := loadCommandAttempt(ctx, in.RequestID)
	if err != nil {
		return false, err
	}
	if found {
		if err := old.check(a); err != nil {
			return false, err
		}
		if old.Status == "committed" {
			return false, nil
		}
		if old.Status != "not_executed" {
			return false, flint.ErrPlanChanged
		}
	}
	if a.Version != a.planVersion(h.revision) {
		return false, flint.ErrPlanChanged
	}
	if found {
		return true, changeCommandStatus(ctx, in.RequestID, old.Status, a.Status)
	}
	return true, db.Table("host_command_attempts").Insert(ctx, db.Values{
		"request_id": in.RequestID, "actor": a.Actor, "scope": a.Scope, "target": a.Target,
		"version": a.Version, "payload_digest": a.PayloadDigest, "status": a.Status,
	})
}

func (h *commandHost) apply(r *web.Request, a commandAttempt) *web.Response {
	in, err := r.Bind[commandInput]()
	if err != nil || in.Email == "" || in.RequestID == "" || in.Version == "" {
		return web.Abort(http.StatusBadRequest)
	}
	a.Version, a.PayloadDigest = in.Version, in.digest()
	switch {
	case a.Target == inviteTarget:
		a.Status = "committed"
	case h.failBeforeSend:
		a.Status = "aborted"
	default:
		a.Status = "pending"
	}
	var execute bool
	err = db.Transaction(r.Context(), func(tx context.Context) error {
		var reserveErr error
		execute, reserveErr = h.reserve(tx, a, in)
		if reserveErr != nil || !execute || a.Target == removeTarget {
			return reserveErr
		}
		return db.Table("host_invitations").Insert(tx, db.Values{"email": in.Email, "request_id": in.RequestID})
	})
	if err != nil {
		return commandFailure(err)
	}
	if !execute {
		return web.JSON(map[string]bool{"applied": true})
	}
	h.applyCalls++
	if a.Target == removeTarget && (a.Status == "aborted" || !h.provider.remove(in)) {
		return web.Abort(http.StatusServiceUnavailable)
	}
	return web.JSON(map[string]bool{"applied": true})
}

func commandFailure(err error) *web.Response {
	switch {
	case errors.Is(err, resource.ErrForbidden):
		return web.Abort(http.StatusForbidden)
	case errors.Is(err, flint.ErrPlanChanged):
		return web.Abort(http.StatusConflict)
	case db.IsUniqueViolation(err):
		return web.JSON(map[string]string{"code": "duplicate"}).WithStatus(http.StatusConflict)
	default:
		return web.Fail(err)
	}
}

func (h *commandHost) lookup(r *web.Request, ref commandAttempt) *web.Response {
	query := r.URL.Query()
	id := query.Get("requestId")
	ref.Version = query.Get("version")
	a, found, err := loadCommandAttempt(r.Context(), id)
	if err != nil {
		return commandFailure(err)
	}
	if !found {
		return web.Abort(http.StatusNotFound)
	}
	if err := a.check(ref); err != nil {
		return commandFailure(err)
	}
	status := a.Status
	switch status {
	case "aborted":
		// Only the host's pre-dispatch failure proves that retry is safe.
		status = "not_executed"
	case "pending", "unknown":
		status = h.provider.lookup(id)
	}
	if status != a.Status {
		if err := changeCommandStatus(r.Context(), id, a.Status, status); err != nil {
			return commandFailure(err)
		}
	}
	return web.JSON(map[string]string{"status": status})
}

// Real requests exercise the panel's principal and preview boundaries. SQLite
// in memory lets us check the host transaction without a disk or a UI build.
func newCommandHost(t *testing.T, rolePreview bool) (*commandHost, *laraveltest.Client, *flint.Panel) {
	t.Helper()
	h := &commandHost{actor: flint.Principal{Namespace: "staff", Subject: "42"}, scope: "team-7", revision: 1}
	cfg := panelConfig()
	cfg.ResolvePrincipal = func(*web.Request) (flint.Principal, bool, error) { return h.actor, true, nil }
	lookup := flint.Get("/commands/{target}/lookup", h.authorize(h.lookup))
	routes := flint.Routes{
		flint.Post("/commands/{target}/preview", h.authorize(h.preview)),
		flint.Post("/commands/{target}/apply", h.authorize(h.apply)),
	}
	var modules []flint.Module
	if rolePreview {
		source := &accessFixtureSource{snapshot: access.Snapshot{
			Generation: 1, Members: []flint.Principal{h.actor}, Superusers: []flint.Principal{h.actor},
			Roles: []access.Role{{ID: "reader", Name: "Reader", Permissions: []string{"members.view"}}},
		}}
		modules = append(modules, access.Module(access.Config{Headless: true, Source: source}), flint.RolePreview())
		// The default GET has no preview route. Even an explicitly exposed
		// read needs the command grant, which the reader role lacks.
		routes = append(routes, flint.Get("/default"+lookup.Path, lookup.Handler))
		lookup.ReadOnlyView = true
		lookup = lookup.Can("members.manage")
	}
	modules = append(modules, flint.Module{ID: "host.commands", Routes: append(routes, lookup)})
	panel := flint.New(cfg, modules...)
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{panel}, Drivers: []db.Driver{sqlite.Driver},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "DB_MAX_CONNECTIONS": "1"}))
	execConnectionFixture(t, app.Context(),
		`CREATE TABLE host_command_attempts (request_id TEXT PRIMARY KEY, actor TEXT, scope TEXT,
			target TEXT, version TEXT, payload_digest TEXT, status TEXT)`,
		"CREATE TABLE host_invitations (email TEXT UNIQUE, request_id TEXT PRIMARY KEY)")
	return h, app, panel
}

func previewCommand(t *testing.T, app *laraveltest.Client, target string) commandInput {
	t.Helper()
	const email = "member@example.test"
	plan := app.PostJSON("/admin/commands/"+target+"/preview", map[string]string{"email": email}).
		AssertOK().AssertDontSee(email).JSON[map[string]string]()
	if plan["summary"] == "" || plan["version"] == "" {
		t.Fatalf("incomplete preview: %v", plan)
	}
	return commandInput{RequestID: commandID, Email: email, Version: plan["version"]}
}

func checkCommandAccess(t *testing.T, app *laraveltest.Client, h *commandHost, path string) {
	t.Helper()
	before := h.provider
	owner, scope := h.actor, h.scope
	denied := func() {
		app.GetJSON(path).AssertForbidden().AssertDontSee("committed").AssertDontSee("member@example.test")
	}
	h.actor.Subject = "43"
	denied()
	h.actor, h.scope = owner, "team-8"
	denied()
	h.scope, h.revoked = scope, true
	denied()
	h.revoked = false
	app.GetJSON(path + "-wrong").AssertConflict().AssertDontSee("committed")
	if h.provider != before {
		t.Fatalf("rejected lookup contacted the provider: before %+v, after %+v", before, h.provider)
	}
}

func TestCommandReconciliationInvitation(t *testing.T) {
	h, app, _ := newCommandHost(t, false)
	const apply = "/admin/commands/" + inviteTarget + "/apply"
	in := previewCommand(t, app, inviteTarget)
	h.revision++
	app.PostJSON(apply, in).AssertConflict()
	app.AssertDatabaseEmpty("host_invitations").AssertDatabaseEmpty("host_command_attempts")

	in = previewCommand(t, app, inviteTarget)
	_ = app.PostJSON(apply, in) // The response was lost after the transaction committed.
	app.AssertDatabaseHas("host_invitations", db.Values{"request_id": commandID, "email": in.Email})
	app.AssertDatabaseHas("host_command_attempts", db.Values{
		"request_id": commandID, "actor": "staff:42", "scope": "team-7", "target": inviteTarget,
		"version": in.Version, "payload_digest": fmt.Sprintf("%x", sha256.Sum256([]byte(in.Email))), "status": "committed",
	})
	path := "/admin" + in.lookup(inviteTarget)
	checkCommandAccess(t, app, h, path)
	app.GetJSON("/admin" + in.lookup(removeTarget)).AssertForbidden()
	h.revision++ // The completed receipt still refers to the original revision.
	for range 2 {
		app.GetJSON(path).AssertOK().AssertExactJSON(map[string]string{"status": "committed"})
	}
	if h.applyCalls != 1 {
		t.Fatalf("expected one invitation after lookup, got %d", h.applyCalls)
	}
	app.PostJSON(apply, in).AssertOK().AssertExactJSON(map[string]bool{"applied": true})
	altered := in
	altered.Email = "other@example.test"
	app.PostJSON(apply, altered).AssertConflict()
	altered = in
	altered.Version = "unconfirmed"
	app.PostJSON(apply, altered).AssertConflict()
	if h.applyCalls != 1 {
		t.Fatalf("replay performed another apply: %d", h.applyCalls)
	}

	// A second request ID reaches the unique email constraint. Its attempted
	// receipt must roll back together with the failed invitation.
	duplicate := previewCommand(t, app, inviteTarget)
	duplicate.RequestID = "abcdef0123456789abcdef0123456789"
	app.PostJSON(apply, duplicate).AssertConflict().AssertJSONPath("code", "duplicate")
	app.AssertDatabaseCount("host_invitations", 1).AssertDatabaseCount("host_command_attempts", 1)
	app.GetJSON("/admin" + duplicate.lookup(inviteTarget)).AssertNotFound()
}

func TestCommandReconciliationRolePreview(t *testing.T) {
	h, app, panel := newCommandHost(t, true)
	err := panel.RunServerRuntime(app.Context(), func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := panel.Access().WaitReady(ctx); err != nil {
			return err
		}
		in := previewCommand(t, app, inviteTarget)
		const apply = "/commands/" + inviteTarget + "/apply"
		preview := app.WithoutRedirects().Get("/admin/access/preview?role=reader").
			AssertStatus(http.StatusFound).Header.Get("Location")
		app.PostJSON(preview+apply, in).AssertForbidden()
		app.AssertDatabaseEmpty("host_command_attempts")
		app.PostJSON("/admin"+apply, in).AssertOK()
		app.GetJSON("/admin/default"+in.lookup(inviteTarget)).AssertOK().AssertJSONPath("status", "committed")
		app.GetJSON(preview + "/default" + in.lookup(inviteTarget)).AssertNotFound()
		app.GetJSON(preview + in.lookup(inviteTarget)).AssertForbidden().AssertDontSee("committed")
		app.GetJSON("/admin"+in.lookup(inviteTarget)).AssertOK().AssertJSONPath("status", "committed")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.applyCalls != 1 {
		t.Fatalf("role preview changed the apply count to %d", h.applyCalls)
	}
}

func TestCommandReconciliationExternalRemoval(t *testing.T) {
	const apply = "/admin/commands/" + removeTarget + "/apply"
	for _, tc := range []struct {
		want                          string
		failBeforeSend, busy, offline bool
	}{
		{want: "committed"},
		{want: "not_executed", failBeforeSend: true},
		{want: "pending", busy: true},
		{want: "unknown", offline: true},
	} {
		t.Run(tc.want, func(t *testing.T) {
			h, app, _ := newCommandHost(t, false)
			h.failBeforeSend, h.provider.inFlight, h.provider.offline = tc.failBeforeSend, tc.busy, tc.offline
			in := previewCommand(t, app, removeTarget)
			_ = app.PostJSON(apply, in)
			path := "/admin" + in.lookup(removeTarget)
			checkCommandAccess(t, app, h, path)
			app.PostJSON(apply, in).AssertConflict() // No evidence yet.
			app.GetJSON(path).AssertOK().AssertExactJSON(map[string]string{"status": tc.want})
			app.AssertDatabaseHas("host_command_attempts", db.Values{"request_id": commandID, "status": tc.want})
			if h.applyCalls != 1 {
				t.Fatalf("lookup repeated apply: %d", h.applyCalls)
			}
			switch tc.want {
			case "not_executed":
				if h.provider.removeCalls != 0 || h.provider.lookupCalls != 0 {
					t.Fatal("aborted dispatch reached the provider")
				}
				h.failBeforeSend = false
				changed := in
				changed.Email = "other@example.test"
				app.PostJSON(apply, changed).AssertConflict()
				app.PostJSON(apply, in).AssertOK().AssertJSONPath("applied", true)
				app.GetJSON(path).AssertOK().AssertJSONPath("status", "committed")
			case "pending", "unknown":
				app.PostJSON(apply, in).AssertConflict()
				app.GetJSON(path).AssertOK().AssertJSONPath("status", tc.want)
				h.provider.inFlight, h.provider.offline = false, false
				app.GetJSON(path).AssertOK().AssertJSONPath("status", "committed")
			}
			if h.provider.removeCalls != 1 || h.provider.lookupCalls == 0 || h.provider.request != in {
				t.Fatalf("expected exactly one removal with the original input, got %+v", h.provider)
			}
		})
	}
}
