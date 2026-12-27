//go:build !flintfast

package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

const (
	catalogReaderEmail = "catalog-reader@example.test"
	catalogReaderRole  = "catalog-reader"
	readerTokensPath   = "/admin/settings/api-tokens"
)

type catalogProcess struct {
	Env        map[string]string `json:"env"`
	API        string            `json:"api"`
	Reader     flint.Principal   `json:"reader"`
	Generation uint64            `json:"generation"`
}

func TestStarterAdminTokensAcrossProcesses(t *testing.T) {
	const child = "FLINT_TEST_CATALOG_PANEL"
	if os.Getenv(child) == "1" {
		var fixture catalogProcess
		if err := json.NewDecoder(os.Stdin).Decode(&fixture); err != nil {
			t.Fatal(err)
		}
		fixture.runPanel(t)
		return
	}
	fixture := catalogProcess{Env: map[string]string{
		"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": "http://127.0.0.1",
		"DATABASE_URL": "sqlite:" + filepath.Join(t.TempDir(), "catalog.sqlite"), "BCRYPT_ROUNDS": "4",
		"SESSION_DRIVER": "cookie", "FLINT_INDEPENDENT_AUTH": "true", "FLINT_ACCESS": "true",
		"FLINT_DEMO_CATALOG": "true", "FLINT_DEMO_API_TOKENS": "true", "FLINT_ACCESS_DIRECTORY": "true",
	}}
	// Keep the API server's local role snapshot unchanged while another
	// process edits the shared database, including the reader's assignment.
	options, apiPanel := bootstrap.BuildWithModules(config.NewEnv(fixture.Env), func(modules []flint.Module) []flint.Module {
		for i := range modules {
			if modules[i].ID == "flint.access" {
				modules[i] = access.Module(access.Config{Administrators: true, RefreshInterval: time.Hour})
			}
		}
		return modules
	})
	setup := laraveltest.New(t, options)
	fixture.seedReader(t, setup, apiPanel)
	server := openStarterBrowser(t, options, apiPanel)
	if apiPanel.Access().Status().Generation != fixture.Generation {
		t.Fatal("API server did not start with the granted reader role")
	}
	fixture.API = server.base.String()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), child+"=1")
	cmd.Stdin = bytes.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("panel subprocess: %v\n%s", err, out)
	}
	account, err := adminauth.FindEmail(setup.Context(), catalogReaderEmail)
	if err != nil || account.SecurityVersion != 2 {
		t.Fatalf("expected the panel to trash and restore the reader: %v", err)
	}
	if got := apiPanel.Access().Status().Generation; got != fixture.Generation {
		t.Fatalf("local snapshot refreshed during the test: got generation %d, want %d", got, fixture.Generation)
	}
}

func (f *catalogProcess) seedReader(t *testing.T, setup *laraveltest.Client, p *flint.Panel) {
	t.Helper()
	setup.Command("migrate --force").AssertSuccessful()
	setup.Command("db:seed demo-catalog --force").AssertSuccessful()
	ctx, cancel := context.WithTimeout(setup.Context(), 5*time.Second)
	defer cancel()
	create := func(email string) flint.Principal {
		t.Helper()
		setup.Command("flint:admin:create "+email, laraveltest.Answer("Administrator password", independentSecret),
			laraveltest.Answer("Repeat the administrator password", independentSecret)).AssertSuccessful()
		account, err := adminauth.FindEmail(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		return flint.Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(account.ID, 10)}
	}
	owner := create(independentEmail)
	f.Reader = create(catalogReaderEmail)
	if err := p.Access().Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Access().Stop()
	if err := p.Access().WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	f.Generation = p.Access().Status().Generation
	for _, change := range []access.Change{
		{Operation: access.AddMember, Principal: f.Reader},
		{Operation: access.PutRole, Role: access.Role{
			ID: catalogReaderRole, Name: "Catalog reader",
			Permissions: []string{flint.ResourcePermission("demo-sellers", resource.List)},
		}},
		{Operation: access.AssignRole, Assignment: access.Assignment{Principal: f.Reader, RoleID: catalogReaderRole}},
	} {
		change.ExpectedGeneration = f.Generation
		next, err := p.Access().Change(flint.WithPrincipal(ctx, owner), change)
		if err != nil {
			t.Fatalf("%s: %v", change.Operation, err)
		}
		f.Generation = next
	}
}

func (f *catalogProcess) runPanel(t *testing.T) {
	t.Helper()
	options, p := bootstrap.Build(config.NewEnv(f.Env), bootstrap.DemoVideo{})
	owner := openStarterBrowser(t, options, p)
	owner.loginAdmin("")
	ownerHeaders := catalogJSONHeaders(t, owner, "/admin/access")
	apiURL, err := url.Parse(f.API)
	if err != nil {
		t.Fatal(err)
	}
	// The API client has neither administrator's session cookie.
	api := starterBrowser{t: t, base: apiURL, client: &http.Client{CheckRedirect: refuseRedirect, Timeout: 10 * time.Second}}
	check := func(raw string, status int) {
		t.Helper()
		response := api.send(http.MethodGet, sellersAPI, "", http.Header{
			"Accept": {"application/json"}, "Authorization": {"Bearer " + raw},
		})
		response.wantStatus(t, status)
		if strings.Contains(response.body, "Northwind Works") != (status == http.StatusOK) {
			t.Fatalf("unexpected catalog visibility for status %d", status)
		}
	}
	member := signInCatalogReader(t, owner)
	token, id := issueCatalogToken(t, member)
	check(token, http.StatusOK)
	f.changeAssignment(t, owner, ownerHeaders, access.RevokeRole)
	check(token, http.StatusForbidden)
	f.changeAssignment(t, owner, ownerHeaders, access.AssignRole)
	check(token, http.StatusOK)

	member.send(http.MethodPost, readerTokensPath+"/"+id+"/revoke", "{}", catalogJSONHeaders(t, member, readerTokensPath)).
		wantStatus(t, http.StatusOK)
	check(token, http.StatusUnauthorized)
	beforeTrash, _ := issueCatalogToken(t, member)
	check(beforeTrash, http.StatusOK)
	path := "/admin/access/administrators/" + f.Reader.Subject
	owner.send(http.MethodDelete, path, `{"revision":"0"}`, ownerHeaders).wantStatus(t, http.StatusOK)
	check(beforeTrash, http.StatusUnauthorized)
	owner.send(http.MethodPatch, path+"/restore", `{"revision":"1"}`, ownerHeaders).wantStatus(t, http.StatusOK)
	check(beforeTrash, http.StatusUnauthorized)
	fresh, _ := issueCatalogToken(t, signInCatalogReader(t, owner))
	check(fresh, http.StatusOK)
	check(beforeTrash, http.StatusUnauthorized)
	check(token, http.StatusUnauthorized)
}

func (f *catalogProcess) changeAssignment(t *testing.T, owner starterBrowser, headers http.Header, operation string) {
	t.Helper()
	payload, err := json.Marshal(access.Change{
		Operation: operation, ExpectedGeneration: f.Generation,
		Assignment: access.Assignment{Principal: f.Reader, RoleID: catalogReaderRole},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := owner.send(http.MethodPost, "/admin/access", string(payload), headers)
	res.wantStatus(t, http.StatusOK)
	var result struct {
		Generation uint64 `json:"generation,string"`
	}
	if err := json.Unmarshal([]byte(res.body), &result); err != nil || result.Generation <= f.Generation {
		t.Fatalf("%s did not publish a new generation: %v", operation, err)
	}
	f.Generation = result.Generation
}

func signInCatalogReader(t *testing.T, owner starterBrowser) starterBrowser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	b := starterBrowser{t: t, base: owner.base, client: &http.Client{
		CheckRedirect: refuseRedirect, Jar: jar, Timeout: 10 * time.Second,
	}}
	page := b.get(adminLoginPath)
	page.wantStatus(t, http.StatusOK)
	b.postForm(adminLoginPath, url.Values{
		"email": {catalogReaderEmail}, "password": {independentSecret}, "_token": {formToken(t, page.body)},
	}).wantRedirect(t, "/admin")
	return b
}

func catalogJSONHeaders(t *testing.T, b starterBrowser, path string) http.Header {
	t.Helper()
	page := b.get(path)
	page.wantStatus(t, http.StatusOK)
	return http.Header{
		"Content-Type": {"application/json"}, "Accept": {"application/json"}, "X-CSRF-TOKEN": {csrfMeta(t, page.body)},
	}
}

func issueCatalogToken(t *testing.T, member starterBrowser) (raw, id string) {
	t.Helper()
	input, err := json.Marshal(map[string]any{
		"name": "Catalog reader", "scopes": []string{"catalog:read"}, "days": 7, "current": independentSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := member.send(http.MethodPost, readerTokensPath, string(input), catalogJSONHeaders(t, member, readerTokensPath))
	res.wantStatus(t, http.StatusCreated)
	var issued struct {
		Token  string `json:"token"`
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(res.body), &issued); err != nil || issued.Token == "" || issued.Record.ID == "" {
		t.Fatal("missing reader token or metadata")
	}
	return issued.Token, issued.Record.ID
}
