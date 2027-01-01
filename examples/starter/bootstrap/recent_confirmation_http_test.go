//go:build !flintfast

package bootstrap //nolint:testpackage // Install the starter policy on the actual compiled routes.

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/operations"
)

const (
	confirmationBase     = "/staff/ops"
	confirmationSettings = confirmationBase + "/settings/confirm"
	confirmationAccess   = confirmationBase + "/access"
	confirmationOrders   = confirmationBase + "/demo-orders"
	confirmationOwner    = "owner@example.test"
	confirmationMember   = "member@example.test"
	confirmationPassword = "Example-only-password-41"
)

// Check route registration, authorization on a second request, and the worker's
// private file through one real starter with a nested mount and local SQLite.
func TestRecentConfirmationStarter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	options, panel := BuildWithModules(config.NewEnv(map[string]string{
		"APP_ENV": "testing", "APP_KEY": crypt.GenerateKey(crypt.AES256CBC), "APP_URL": "http://127.0.0.1",
		"BCRYPT_ROUNDS": "4", "APP_BASE_PATH": root, "DATABASE_URL": "sqlite:" + filepath.Join(root, "test.sqlite"),
		"FLINT_BASE_PATH": confirmationBase, "FLINT_INDEPENDENT_AUTH": "true", "FLINT_DEMO_GALLERY": "true",
		"FLINT_DEMO_MESSAGES": "false", "FLINT_DEMO_POSTS": "false", "FLINT_DEMO_API_TOKENS": "false",
		"FLINT_DEMO_PRODUCT_UPLOADS": "false", "FLINT_DEMO_CLIENTS": "false", "FLINT_BACKGROUND_OPERATIONS": "true",
	}), func(modules []flint.Module) []flint.Module {
		return withRecentConfirmation(config.NewEnv(map[string]string{"FLINT_CONFIRMATION_WINDOW": "15m"}), modules)
	})
	app := laraveltest.New(t, options)
	app.Command("migrate --force").AssertSuccessful()
	app.Command("db:seed demo-catalog").AssertSuccessful()
	for _, email := range []string{confirmationOwner, confirmationMember} {
		app.Command("flint:admin:create "+email, laraveltest.Answer("Administrator password", confirmationPassword),
			laraveltest.Answer("Repeat the administrator password", confirmationPassword)).AssertSuccessful()
	}
	err := panel.RunServerRuntime(app.Context(), func(ctx context.Context) error {
		if err := panel.Access().WaitReady(ctx); err != nil {
			return err
		}
		checkConfirmationAccess(t, ctx, app, panel)
		checkConfirmationOrders(t, ctx, app)
		checkConfirmationGallery(t, app)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func confirmationLogin(app *laraveltest.Client, email string) *webtest.Client {
	const path = confirmationBase + "/login"
	client := app.Client.NewBrowser().WithoutRedirects()
	page := client.Get(path).AssertOK()
	login := client.Post(path, url.Values{
		"_token": {page.Request.Session().Token()}, "email": {email}, "password": {confirmationPassword},
	}).AssertRedirect(confirmationBase)
	return client.WithHeader("X-CSRF-Token", login.Request.Session().Token())
}

func confirmIdentity(client *webtest.Client) {
	client.Post(confirmationSettings, url.Values{"action": {"confirm"}, "current": {confirmationPassword}}).
		AssertRedirect(confirmationSettings)
}

func checkConfirmationAccess(t *testing.T, ctx context.Context, app *laraveltest.Client, panel *flint.Panel) {
	t.Helper()
	const directory = confirmationAccess + "/administrators"
	owner := confirmationLogin(app, confirmationOwner)
	owner.Get(directory).AssertOK().AssertProp("total", 2)
	generation := owner.GetJSON(confirmationAccess).AssertOK().JSON[struct {
		Snapshot access.Snapshot `json:"snapshot"`
	}]().Snapshot.Generation
	member := flint.Principal{Namespace: "flint-admin", Subject: "2"}
	role := access.Role{ID: "operator", Name: "Operator", Permissions: []string{access.RolesView}}
	changes := []access.Change{
		{Operation: access.CreateRole, Role: role},
		{Operation: access.AddMember, Principal: member},
		{Operation: access.AssignRole, Assignment: access.Assignment{Principal: member, RoleID: role.ID}},
		{Operation: access.PutRole, Role: access.Role{
			ID: role.ID, Name: role.Name, Permissions: []string{access.RolesView, access.RolesManage},
		}},
	}
	revision := map[string]string{"revision": "0"}
	owner.DeleteJSON(directory+"/2", revision).AssertStatus(http.StatusLocked)
	for _, change := range changes {
		change.ExpectedGeneration = generation
		owner.PostJSON(confirmationAccess, change).AssertStatus(http.StatusLocked)
	}
	confirmIdentity(owner)
	owner.Get(directory).AssertOK().AssertProp("total", 2)
	owner.GetJSON(confirmationAccess).AssertOK().AssertJSONPath("snapshot.generation", strconv.FormatUint(generation, 10))
	apply := func(change access.Change) {
		t.Helper()
		change.ExpectedGeneration = generation
		generation++
		owner.PostJSON(confirmationAccess, change).AssertOK().AssertJSONPath("generation", strconv.FormatUint(generation, 10))
	}
	for _, change := range changes {
		apply(change)
	}
	// Management reads the writer. Personal settings and preview use the
	// locally published snapshot. Wait for the grant before opening the form.
	waitForPublication := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		watch := panel.Access().Watch(ctx)
		for panel.Access().Status().Generation < generation {
			if _, open := <-watch; !open {
				t.Fatalf("generation %d was not published", generation)
			}
		}
	}
	waitForPublication()

	operator := confirmationLogin(app, confirmationMember)
	command := access.Change{
		ExpectedGeneration: generation, Operation: access.CreateRole,
		Role: access.Role{ID: "reader", Name: "Reader", Permissions: []string{access.RolesView}},
	}
	operator.GetJSON(confirmationAccess).AssertOK().AssertJSONPath("capabilities.canManageRoles", true)
	operator.PostJSON(confirmationAccess, command).AssertStatus(http.StatusLocked)
	operator.Get(confirmationSettings).AssertOK()
	apply(access.Change{Operation: access.PutRole, Role: role}) // remove management while confirmation is open
	confirmIdentity(operator)
	command.ExpectedGeneration = generation
	operator.PostJSON(confirmationAccess, command).AssertForbidden()
	owner.GetJSON(confirmationAccess).AssertOK().AssertJSONPath("snapshot.generation", strconv.FormatUint(generation, 10))

	waitForPublication()
	preview := confirmationAccess + "/preview/view/operator/" + base64.RawURLEncoding.EncodeToString([]byte(confirmationBase))
	owner.Get(preview + "/access").AssertOK().AssertSee("Role preview: Operator")
	owner.PostJSON(preview+"/access", command).AssertForbidden()
	owner.Get(preview + "/settings/confirm").AssertNotFound()
	owner.DeleteJSON(directory+"/1", revision).AssertForbidden()
	owner.DeleteJSON(directory+"/2", revision).AssertOK()
	owner.Get(directory).AssertOK().AssertProp("total", 1)
	owner.Get(directory+"?filter.deleted=true").AssertOK().AssertProp("rows.0.revision", "1")
}

func checkConfirmationOrders(t *testing.T, ctx context.Context, app *laraveltest.Client) {
	t.Helper()
	client := confirmationLogin(app, confirmationOwner)
	for range 2 {
		order := models.DemoOrder{SellerID: 1, Fulfillment: "pickup", Revision: 1}
		if err := model.Create(ctx, &order); err != nil {
			t.Fatal(err)
		}
	}
	page := client.Get(confirmationOrders).AssertOK().AssertProp("total", 3)
	selected := []map[string]string{{"id": "1", "revision": "1"}, {"id": "3", "revision": "1"}}
	single := map[string]any{"revision": "1", "values": map[string]string{"reason": "stock"}, "confirmed": true}
	bulk := map[string]any{"records": selected, "values": single["values"], "confirmed": true}
	manifest := map[string]any{
		"phase": "apply", "requestId": "0123456789abcdef0123456789abcdef",
		"selection": map[string]any{
			"mode": "selected", "context": page.Prop[string]("collectionActions.0.context"), "records": selected,
		},
	}
	export := url.Values{"format": {"csv"}}
	const (
		cancelOne  = confirmationOrders + "/2/actions/cancel"
		cancelBulk = confirmationOrders + "/bulk-actions/cancel"
		document   = confirmationOrders + "/collection-actions/manifest"
		direct     = confirmationOrders + "/export"
		enqueue    = direct + "/queue"
	)
	queue := client.WithHeader("Idempotency-Key", "order-export")
	client.PostJSON(cancelOne, single).AssertStatus(http.StatusLocked)
	client.PostJSON(cancelBulk, bulk).AssertStatus(http.StatusLocked)
	client.PostJSON(document, manifest).AssertStatus(http.StatusLocked).AssertHeaderMissing("Content-Disposition")
	client.Post(direct, export).AssertStatus(http.StatusLocked).AssertHeaderMissing("Content-Disposition").AssertDontSee("pickup")
	queue.Post(enqueue, export).AssertStatus(http.StatusLocked)
	confirmIdentity(client)
	count := func(table string, want int) {
		t.Helper()
		if n, err := db.Table(table).Count(ctx); err != nil || n != want {
			t.Fatalf("%s rows = %d, want %d, err = %v", table, n, want, err)
		}
	}
	count("flint_operations", 0)
	count("jobs", 0)
	checkOrders := func(status string, revision int64) {
		t.Helper()
		for _, id := range []int64{1, 2, 3} {
			order, err := model.Find[models.DemoOrder](ctx, id)
			if err != nil || order.Status != status || order.Revision != revision {
				t.Fatalf("order %d: status %s revision %d, err = %v", id, order.Status, order.Revision, err)
			}
		}
	}
	checkOrders(models.OrderDraft, 1)
	client.PostJSON(document, manifest).AssertOK().
		AssertJSONPath("effect.download.dataBase64", base64.StdEncoding.EncodeToString([]byte("Order,Revision\n1,1\n3,1\n")))
	client.PostJSON(cancelOne, single).AssertOK()
	client.PostJSON(cancelBulk, bulk).AssertOK()
	checkOrders(models.OrderCancelled, 2)
	client.Post(direct, export).AssertOK().AssertHeaderPresent("Content-Disposition").AssertSee("pickup")
	op := queue.Post(enqueue, export).AssertStatus(http.StatusAccepted).JSON[operations.Operation]()
	count("flint_operations", 1)
	count("jobs", 1)
	app.Command("queue:work --stop-when-empty").AssertSuccessful()
	count("jobs", 0)
	client.GetJSON(confirmationBase+"/operations/"+op.ID).AssertOK().AssertJSONPath("status", operations.Ready)
	result := confirmationBase + "/operations/" + op.ID + "/download"
	client.Get(result).AssertOK().AssertSee("pickup")
	app.Travel(15 * time.Minute)
	client.Get(result).AssertStatus(http.StatusLocked).AssertHeaderMissing("Content-Disposition").AssertDontSee("pickup")
	client.WithHeader("Accept", "text/html").Get(result).AssertRedirect(confirmationSettings)
	confirmIdentity(client)
	client.Get(result).AssertOK().AssertSee("pickup")
	count("flint_operations", 1)
}

func checkConfirmationGallery(t *testing.T, app *laraveltest.Client) {
	t.Helper()
	const (
		stock     = confirmationBase + "/ui-gallery/stock"
		requestID = "abcdef0123456789abcdef0123456789"
	)
	client := confirmationLogin(app, confirmationOwner)
	version := client.PostJSON(stock+"/preview", map[string]int{"quantity": 7}).AssertOK().JSON[map[string]string]()["version"]
	input := map[string]any{"quantity": 7, "requestId": requestID, "version": version}
	lookup := stock + "/lookup?" + url.Values{"requestId": {requestID}, "version": {version}}.Encode()
	client.PostJSON(stock+"/apply", input).AssertStatus(http.StatusLocked)
	confirmIdentity(client)
	client.GetJSON(lookup).AssertOK().AssertJSONPath("status", "unknown")
	client.PostJSON(stock+"/apply", input).AssertOK().AssertJSONPath("applied", true)
	client.GetJSON(lookup).AssertOK().AssertJSONPath("status", "committed").AssertJSONPath("quantity", 7)
}
