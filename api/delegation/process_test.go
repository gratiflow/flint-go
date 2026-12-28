//go:build !flintfast

package delegation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/delegation"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type flowBook struct {
	ID   int64  `db:"id,pk"`
	Name string `db:"name"`
	Note string `db:"note"`
}

func (flowBook) TableName() string { return "books" }

func flowAPI(t *testing.T, dsn, issuer string, now func() time.Time) *laraveltest.Client {
	t.Helper()
	verifier, _ := flowServer(t, issuer, now, nil)
	return flowResourceAPI(t, dsn, verifier.Authenticate)
}

func flowResourceAPI(t *testing.T, dsn string, authenticate func(*web.Request) (api.Identity, error)) *laraveltest.Client {
	t.Helper()
	return startFlowAPI(t, dsn, flowResources(authenticate))
}

func flowResources(authenticate func(*web.Request) (api.Identity, error)) api.Config {
	books := flint.Model(flint.Resource[flowBook]{
		Key: "books", Title: "Books", ReadOnly: true, Scope: flint.AllRows[flowBook],
		Authorize: func(ctx context.Context, _ resource.Operation, _ *flowBook) error {
			owner, ok := flint.PrincipalFrom(ctx)
			if !ok || owner.Namespace != "laravel" || owner.Subject != "1" {
				return resource.ErrForbidden
			}
			return nil
		},
		Fields: []flint.Field{fields.Integer("id", "ID"), fields.Text("name", "Name"), fields.Text("note", "Note")},
	})
	return api.Config{
		Resources: []flint.Registration{books},
		Publications: []api.Publication{{
			Name: "books", Resource: "books", Path: "/books", List: []string{"id", "name"},
			Authenticate: authenticate,
			Authorize: func(ctx context.Context, op api.Operation) error {
				id, ok := api.Current(ctx)
				client := delegation.ClientID(ctx)
				if !ok || id.CredentialID == "" || (client != "reader" && client != "archive") ||
					op != api.List || !slices.Equal(id.Scopes, []string{flowScope}) {
					return resource.ErrForbidden
				}
				return nil
			},
		}},
	}
}

func startFlowAPI(t *testing.T, dsn string, cfg api.Config) *laraveltest.Client {
	t.Helper()
	server, err := api.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server}},
		laraveltest.Env(map[string]string{"DATABASE_URL": dsn}))
}

type apiChecks struct {
	Issuer  string    `json:"issuer"`
	Now     time.Time `json:"now"`
	Reader  string    `json:"reader"`
	Archive string    `json:"archive"`
	Revoked bool      `json:"revoked"`
}

const flowDB = "FLINT_OAUTH_TEST_DB"

func TestDelegationAcrossProcesses(t *testing.T) {
	if dsn := os.Getenv(flowDB); dsn != "" {
		checkStandaloneAPI(t, dsn)
		return
	}
	h := newFlowHost(t)
	reader, archive := h.prompt(t, "reader"), h.prompt(t, "archive")
	check := apiChecks{
		Issuer: h.server.URL, Now: h.now(),
		Reader: reader.issue(t, reader.approve(t)), Archive: archive.issue(t, archive.approve(t)),
	}
	h.connections(t, "archive", "reader")
	check.run(t, h.dsn)

	pending := h.prompt(t, "reader")
	unredeemed := h.prompt(t, "reader")
	code := unredeemed.approve(t)
	input := map[string]string{"clientId": "reader"}
	h.csrf = ""
	h.request(t, "/oauth/revoke", input, http.StatusForbidden)
	h.connections(t, "archive", "reader")
	h.refreshCSRF(t)
	h.request(t, "/oauth/revoke", input, http.StatusNoContent)
	h.connections(t, "archive")
	h.request(t, "/oauth/authorize", pending.decision(true), http.StatusBadRequest)
	unredeemed.rejected(t, code)
	check.Revoked = true
	check.run(t, h.dsn)
	// The other process replaced the account. The new generation must
	// not see applications connected by the previous account.
	h.connections(t)
	replacement := h.prompt(t, "reader")
	replacement.issue(t, replacement.approve(t))
	h.connections(t, "reader")
}

func (c apiChecks) run(t *testing.T, dsn string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.v", "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), flowDB+"="+dsn)
	// Bearers travel only in the pipe, never as process arguments or environment variables.
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: "+t.Name()+" ")) {
		t.Fatalf("standalone API: %v\n%s", err, out)
	}
}

func checkStandaloneAPI(t *testing.T, dsn string) {
	t.Helper()
	var c apiChecks
	if err := json.NewDecoder(os.Stdin).Decode(&c); err != nil {
		t.Fatal(err)
	}
	app := flowAPI(t, dsn, c.Issuer, func() time.Time { return c.Now })
	for _, path := range []string{"/admin", "/login", "/oauth/authorize", "/oauth/connections"} {
		app.GetJSON(path).AssertNotFound()
	}
	app.PostJSON("/oauth/token", nil).AssertNotFound()
	app.PostJSON("/oauth/revoke", nil).AssertNotFound()
	app.GetJSON("/api/books").AssertUnauthorized()
	reader, archive := app.WithToken(c.Reader), app.WithToken(c.Archive)
	archive.GetJSON("/api/books").AssertOK().AssertJSONPath("items.0.name", "Atlas").AssertJSONMissingPath("items.0.note")
	if c.Revoked {
		reader.GetJSON("/api/books").AssertUnauthorized().AssertDontSee("Atlas")
		flowSQL(t, app.Context(), "UPDATE flow_users SET epoch = '2'")
		archive.GetJSON("/api/books").AssertUnauthorized()
		return
	}
	reader.GetJSON("/api/books").AssertOK()
	flowSQL(t, app.Context(), "UPDATE flow_users SET can_read = 0")
	reader.GetJSON("/api/books").AssertForbidden().AssertDontSee("Atlas")
	archive.GetJSON("/api/books").AssertForbidden()
	flowSQL(t, app.Context(), "UPDATE flow_users SET can_read = 1")
	archive.GetJSON("/api/books").AssertOK()
}
