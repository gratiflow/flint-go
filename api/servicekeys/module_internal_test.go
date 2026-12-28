package servicekeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	keys "github.com/assurrussa/api"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/internal/panel"
)

func testScreen(t *testing.T, store Store) screen {
	t.Helper()
	svc, err := New(store, Config{Keys: keys.Config{Scopes: []string{"read"}, DefaultTTL: day, MaxTTL: day}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Error(err)
		}
	})
	return screen{service: svc}
}

func screenStore(t *testing.T, count *int) (context.Context, *keystore.Store) {
	t.Helper()
	ctx := laraveltest.New(t, laravel.Options{
		Drivers:       []db.Driver{sqlite.Driver},
		QueryListener: func(context.Context, db.ExecutedQuery) { *count++ },
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	store, err := keystore.New(keystore.Config{Prefix: "local_"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, store
}

func seedScreen(t *testing.T, ctx context.Context, store *keystore.Store) {
	t.Helper()
	for i := range pageSize + 1 {
		client := keys.Client{ID: fmt.Sprintf("c%02d", i), Scopes: []string{"read"}}
		if err := store.CreateClient(ctx, client); err != nil {
			t.Fatal(err)
		}
		if i >= 2 {
			continue // Include clients with no credentials and a lookahead client.
		}
		for j := range pageSize + 1 {
			id := fmt.Sprintf("%s-k%02d", client.ID, j)
			cred := keys.Credential{ID: id, ClientID: client.ID, Generation: 1, Scopes: client.Scopes}
			version := keys.SecretVersion{ID: "v-" + id, CredentialID: id, Generation: 1, ExpiresAt: store.Now().Add(day)}
			if err := store.Issue(ctx, cred, version); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestScreenBatchesVisibleKeys(t *testing.T) {
	t.Parallel()
	var queries int
	ctx, store := screenStore(t, &queries)
	screen := testScreen(t, store)
	seedScreen(t, ctx, store)
	job := Job{OperationID: "waiting", CredentialID: "c01-k19", Generation: 1}
	if _, err := screen.service.Rotate(ctx, job); err != nil {
		t.Fatal(err)
	}
	load := func(q url.Values, want int) screenData {
		t.Helper()
		queries = 0
		data := screenData{URL: settingsPath}
		if err := screen.load(ctx, &data, q); err != nil {
			t.Fatal(err)
		}
		if queries != want {
			t.Errorf("load %v: got %d queries, want %d", q, queries, want)
		}
		return data
	}
	data := load(nil, 3)
	if len(data.Clients) != pageSize || data.NextURL != settingsPath+"?after=c19" || len(data.Clients[2].Keys) != 0 {
		t.Fatal("unexpected client page")
	}
	for _, client := range data.Clients[:2] {
		cursor := client.ID + "-k19"
		if len(client.Keys) != pageSize || client.NextKeysURL != settingsPath+"?client="+client.ID+"&afterKey="+cursor {
			t.Fatalf("unexpected key page for %s", client.ID)
		}
		for i, k := range client.Keys {
			if k.ID != fmt.Sprintf("%s-k%02d", client.ID, i) || (k.Pending != nil) != (k.ID == job.CredentialID) {
				t.Fatalf("unexpected key or rotation for %s at index %d", client.ID, i)
			}
		}
	}
	if p := data.Clients[1].Keys[19].Pending; p.OperationID != job.OperationID || !p.CanConfirm || p.Expired {
		t.Fatalf("unexpected pending rotation: %+v", p)
	}
	filtered := load(url.Values{"afterKey": {"c00-k19"}}, 3)
	if len(filtered.Clients[0].Keys) != 1 || filtered.Clients[0].Keys[0].ID != "c00-k20" ||
		len(filtered.Clients[1].Keys) != pageSize {
		t.Fatal("cursor should apply within each client's page")
	}
	next := load(url.Values{"client": {"c00"}, "afterKey": {"c00-k19"}}, 3)
	if len(next.Clients) != 1 || len(next.Clients[0].Keys) != 1 || next.Clients[0].Keys[0].ID != "c00-k20" ||
		next.Clients[0].NextKeysURL != "" || next.BackToClientsURL != settingsPath {
		t.Fatal("unexpected second key page")
	}
	last := load(url.Values{"after": {"c19"}}, 2)
	if len(last.Clients) != 1 || last.Clients[0].ID != "c20" || last.NextURL != "" {
		t.Fatal("unexpected second client page")
	}
	err := screen.load(ctx, &screenData{}, url.Values{"afterKey": {strings.Repeat("k", 129)}})
	if !errors.Is(err, keys.ErrInvalid) {
		t.Fatalf("overlong cursor: %v", err)
	}
}

type customScreenStore struct{ *keystore.Store }

func (s customScreenStore) Credentials(context.Context, string, string, int) ([]keys.Credential, error) {
	return []keys.Credential{{ID: "custom"}}, nil
}

func (s customScreenStore) PendingForCredential(context.Context, string) (keystore.Rotation, error) {
	return keystore.Rotation{}, keys.ErrUnavailable
}

func TestScreenHonorsStoreOverrides(t *testing.T) {
	t.Parallel()
	var queries int
	ctx, store := screenStore(t, &queries)
	if err := store.CreateClient(ctx, keys.Client{ID: "empty"}); err != nil {
		t.Fatal(err)
	}
	screen := testScreen(t, customScreenStore{store})
	if err := screen.load(ctx, &screenData{}, nil); !errors.Is(err, keys.ErrUnavailable) {
		t.Fatalf("expected error from custom pending lookup: %v", err)
	}
}

func TestInitialVersionDoesNotReadRotation(t *testing.T) {
	t.Parallel()
	var queries int
	ctx, store := screenStore(t, &queries)
	service := testScreen(t, store).service
	client, err := service.Manager().CreateClient(ctx, "CRM", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	issue := keys.IssueRequest{ClientID: client.ID, Name: "CRM", Scopes: client.Scopes}
	issued, err := service.Manager().IssueOnce(ctx, "issue", issue)
	if err != nil {
		t.Fatal(err)
	}
	// The original version still authenticates during rotation, even though
	// its credential now reports a higher generation.
	job := Job{OperationID: "rotate", CredentialID: issued.Receipt.Credential.ID, Generation: 1}
	if _, err := service.Rotate(ctx, job); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+issued.Issued.Token)
	queries = 0
	identity, err := service.Authenticate(web.NewRequest(req).WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if identity.AfterSuccess != nil {
		identity.AfterSuccess(ctx)
	}
	if queries != 1 {
		t.Fatalf("initial version used %d queries, want just the verification read", queries)
	}
}

func TestCommandResponseProtectsOneTimeSecret(t *testing.T) {
	t.Parallel()
	var queries int
	ctx, store := screenStore(t, &queries)
	ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: "test", Subject: "operator"})
	h := testScreen(t, store)
	client, err := h.service.Manager().CreateClient(ctx, "CRM", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(body string) *web.Request {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, settingsPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return web.NewRequest(req).WithContext(ctx)
	}
	body := fmt.Sprintf(`{"action":"issue","clientId":%q,"operationId":"first","name":"CRM","scopes":["read"],"days":1}`, client.ID)
	if first := checkCommandResponse(t, h, request(body), http.StatusOK); first.Token == "" || first.Replayed {
		t.Fatal("expected one-time token")
	}
	if replay := checkCommandResponse(t, h, request(body), http.StatusOK); replay.Token != "" || !replay.Replayed {
		t.Fatal("expected replay marker only")
	}
	if failure := checkCommandResponse(t, h, request("{}"), http.StatusUnprocessableEntity); failure != (reply{}) {
		t.Fatal("expected empty error response")
	}
}

func checkCommandResponse(t *testing.T, h screen, req *web.Request, status int) reply {
	t.Helper()
	res := h.submit(req)
	if res.Status != status {
		t.Fatalf("status = %d, want %d", res.Status, status)
	}
	if res.Header.Get("Cache-Control") != "private, no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("missing sensitive response headers for status %d", status)
	}
	var result reply
	if err := json.Unmarshal(res.Body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
