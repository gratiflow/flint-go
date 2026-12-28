package delegation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"
	"go.laravel.com/web"
	"golang.org/x/oauth2"

	"github.com/gratiflow/flint-go/internal/panel"
)

type storeFixture struct {
	*Store
	now    time.Time
	intent Intent
}

func openStore(t *testing.T) (context.Context, storeFixture) {
	t.Helper()
	ctx := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"})).Context()
	s, err := NewStore("test_")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Migration().Run(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 11, 0, 0, 111, time.UTC)
	return ctx, storeFixture{Store: s, now: now, intent: Intent{
		Grant: Grant{
			Issuer: "https://issuer.test", Audience: "calendar", ClientID: "App", CredentialID: "credential",
			Owner: panel.Principal{Namespace: "sso", Subject: "User"}, Epoch: "generation", Scopes: []string{"read"},
			ExpiresAt: now.Add(time.Minute),
		},
		RedirectURI: "https://client.test/callback", State: "private-state", Challenge: "challenge", Registration: "registered",
	}}
}

func storeHash(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])
}

func (f storeFixture) start(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	in := f.intent
	in.Grant.CredentialID = id
	request := storeHash("request-" + id)
	if err := f.Begin(ctx, request, in); err != nil {
		t.Fatal(err)
	}
	return request
}

func (f storeFixture) approve(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	request := f.start(t, ctx, id)
	code := storeHash("code-" + id)
	decision, err := f.Decide(ctx, request, f.intent.Grant.Owner, code, f.now, f.now.Add(time.Minute))
	if err != nil || decision.State != f.intent.State {
		t.Fatalf("approval lost state: %v", err)
	}
	return code
}

func (f storeFixture) issue(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	code := f.approve(t, ctx, id)
	token := storeHash("token-" + id)
	if _, err := f.Exchange(ctx, code, token, f.now, f.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return token
}

func TestStoreMigrationResumesPartialDDL(t *testing.T) {
	t.Parallel()
	if _, err := NewStore("bad.prefix"); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid prefix accepted")
	}
	ctx, f := openStore(t)
	token := f.issue(t, ctx, "before")
	if err := schema.Alter(ctx, f.table, func(b *schema.Blueprint) {
		b.DropUnique("test_oauth_code_uq")
		b.DropUnique("test_oauth_token_uq")
		b.DropIndex("test_oauth_owner_idx")
		b.DropIndex("test_oauth_prune_idx")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Table(f.guard).WhereEq("id", 1).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.Begin(ctx, storeHash("request-after"), f.intent); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("missing serialization row should stop writes with a storage failure: %v", err)
	}
	for range 2 {
		if err := f.Migration().Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, column := range []string{codeColumn, tokenColumn} {
		if ok, err := schema.HasUnique(ctx, f.table, column); err != nil || !ok {
			t.Fatalf("missing unique %s: %v", column, err)
		}
	}
	for _, name := range []string{"test_oauth_owner_idx", "test_oauth_prune_idx"} {
		if ok, err := schema.HasIndex(ctx, f.table, name); err != nil || !ok {
			t.Fatalf("missing index %s: %v", name, err)
		}
	}
	if _, err := f.Token(ctx, token, f.now); err != nil {
		t.Fatal(err)
	}
	f.issue(t, ctx, "after")
}

func TestStoreConsentIsOneUseAndOwnerBound(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	for _, bad := range []string{"plaintext", strings.Repeat("F", 64), strings.Repeat("0", 63)} {
		if err := f.Begin(ctx, bad, f.intent); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid digest: %v", err)
		}
	}
	request := f.start(t, ctx, "consent")
	g := f.intent.Grant
	if err := f.Begin(ctx, request, f.intent); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("duplicate request: %v", err)
	}
	other := g.Owner
	other.Subject = "user"
	if _, err := f.Decide(ctx, request, other, "", f.now, time.Time{}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("foreign denial: %v", err)
	}
	denied, err := f.Decide(ctx, request, g.Owner, "", f.now, time.Time{})
	if err != nil || denied.State != f.intent.State {
		t.Fatalf("denial lost state: %v", err)
	}
	if _, err = f.Decide(ctx, request, g.Owner, storeHash("code"), f.now, g.ExpiresAt); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("decision replay: %v", err)
	}
	request = f.start(t, ctx, "expired")
	if _, err = f.Decide(ctx, request, g.Owner, "", g.ExpiresAt, time.Time{}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expired decision: %v", err)
	}
}

func TestStoreRevokesExactlyOneApplication(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	g := f.intent.Grant
	pending := f.start(t, ctx, "pending")
	code := f.approve(t, ctx, "unexchanged")
	token := f.issue(t, ctx, "issued")
	second := f.issue(t, ctx, "another-device")
	unrelated := make([]string, 0, 5)
	for _, change := range []func(*Grant){
		func(g *Grant) { g.Owner.Subject = "user" },
		func(g *Grant) { g.Owner.Namespace = "other" },
		func(g *Grant) { g.Issuer = "https://other.test" },
		func(g *Grant) { g.Audience = "contacts" },
		func(g *Grant) { g.ClientID = "app" },
	} {
		other := f
		change(&other.intent.Grant)
		id := ownerKey(other.intent.Grant.Issuer, other.intent.Grant.Audience, other.intent.Grant.Owner)
		unrelated = append(unrelated, other.issue(t, ctx, id))
	}
	before, err := f.Grants(ctx, g.Issuer, g.Audience, g.Owner, f.now)
	if err != nil || len(before) != 3 {
		t.Fatalf("expected just three active grants, got %d: %v", len(before), err)
	}
	for range 2 {
		if err = f.Revoke(ctx, g.Issuer, g.Audience, g.Owner, g.ClientID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.Decide(ctx, pending, g.Owner, "", f.now, time.Time{}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("pending consent survived revocation: %v", err)
	}
	if _, err = f.Exchange(ctx, code, storeHash("late"), f.now, g.ExpiresAt); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("unused code survived revocation: %v", err)
	}
	for _, d := range []string{token, second} {
		if _, err = f.Token(ctx, d, f.now); !errors.Is(err, ErrInvalidGrant) {
			t.Fatalf("token survived revocation: %v", err)
		}
	}
	for _, d := range unrelated {
		if _, err = f.Token(ctx, d, f.now); err != nil {
			t.Fatal(err)
		}
	}
	after, err := f.Grants(ctx, g.Issuer, g.Audience, g.Owner, f.now)
	if err != nil || len(after) != 1 || after[0].ClientID != "app" {
		t.Fatalf("expected the other client only: %v", err)
	}
}

func TestStoreCollidingDigestsRollBack(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	original := f.issue(t, ctx, "first")
	request := f.start(t, ctx, "second")
	g := f.intent.Grant
	_, err := f.Decide(ctx, request, g.Owner, storeHash("code-first"), f.now, g.ExpiresAt)
	if !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("duplicate code: %v", err)
	}
	code := storeHash("code-second")
	if _, err = f.Decide(ctx, request, g.Owner, code, f.now, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Exchange(ctx, code, original, f.now, g.ExpiresAt); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("duplicate token: %v", err)
	}
	if _, err = f.Exchange(ctx, code, storeHash("token-second"), f.now, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Token(ctx, original, f.now); err != nil {
		t.Fatal(err)
	}
}

func TestStoreConcurrentExchangeRevokesIssuedToken(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	code := f.approve(t, ctx, "simultaneous")
	tokens := []string{storeHash("first"), storeHash("second")}
	results := make(chan error, len(tokens))
	start := make(chan struct{})
	for _, token := range tokens {
		go func() {
			<-start
			_, err := f.Exchange(ctx, code, token, f.now, f.now.Add(time.Hour))
			results <- err
		}()
	}
	close(start)
	var issued, rejected int
	for range tokens {
		err := <-results
		switch {
		case err == nil:
			issued++
		case errors.Is(err, ErrInvalidGrant):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	if issued != 1 || rejected != 1 {
		t.Fatalf("issued=%d, rejected=%d", issued, rejected)
	}
	for _, token := range tokens {
		if _, err := f.Token(ctx, token, f.now); !errors.Is(err, ErrInvalidGrant) {
			t.Fatalf("replay did not permanently revoke the token: %v", err)
		}
	}
}

func TestStoreCodeAndTokenLifetimesAreIndependent(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	g := f.intent.Grant
	shortCode := storeHash("code-long")
	long := f.issue(t, ctx, "long")
	longCode := f.approve(t, ctx, "short")
	short := storeHash("short")
	early := f.now.Add(time.Second)
	if _, err := f.Exchange(ctx, longCode, short, f.now, early); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Token(ctx, short, early); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expired bearer: %v", err)
	}
	grants, err := f.Grants(ctx, g.Issuer, g.Audience, g.Owner, early)
	if err != nil || len(grants) != 1 || grants[0].CredentialID != "long" {
		t.Fatalf("unexpected active grants: %v", err)
	}
	if n, err := f.Prune(ctx, g.ExpiresAt.Add(-time.Nanosecond), 10); err != nil || n != 0 {
		t.Fatalf("premature pruning: %d %v", n, err)
	}
	for _, code := range []string{shortCode, longCode} {
		in, err := f.Code(ctx, code, early)
		if err != nil || !in.Grant.ExpiresAt.Equal(g.ExpiresAt) || in.State != "" ||
			in.Challenge != f.intent.Challenge || in.RedirectURI != f.intent.RedirectURI || in.Registration != f.intent.Registration {
			t.Fatalf("lost code binding: %v", err)
		}
		in, err = f.Code(ctx, code, g.ExpiresAt)
		if code == longCode && !errors.Is(err, ErrInvalidGrant) {
			t.Fatalf("expired code and token: %v", err)
		}
		if code == shortCode && (err != nil || !in.Grant.ExpiresAt.Equal(g.ExpiresAt)) {
			t.Fatalf("lost original deadline for a live token: %v", err)
		}
	}
	if _, err = f.Exchange(ctx, longCode, storeHash("late"), g.ExpiresAt, f.now.Add(time.Hour)); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expired code exchanged: %v", err)
	}
	f.start(t, ctx, "old-request")
	for _, want := range []int{1, 1, 0} {
		if n, err := f.Prune(ctx, g.ExpiresAt, 1); err != nil || n != want {
			t.Fatalf("prune got %d, want %d: %v", n, want, err)
		}
	}
	if _, err = f.Token(ctx, long, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Prune(ctx, f.now.Add(time.Hour), 10); err != nil || n != 1 {
		t.Fatalf("bearer never pruned: %d %v", n, err)
	}
}

func TestStoreCanceledConsentAndClientRegistration(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	g := f.intent.Grant
	client := Client{ID: g.ClientID, Name: "App", RedirectURIs: []string{f.intent.RedirectURI}, Scopes: g.Scopes}
	f.intent.Registration = registration(client)
	cfg := localConfig()
	cfg.Issuer, cfg.Audience, cfg.Clients, cfg.Now = g.Issuer, g.Audience, []Client{client}, func() time.Time { return f.now }
	server, err := NewServer(cfg, f.Store)
	if err != nil {
		t.Fatal(err)
	}
	h := routes{Server: server}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	pending := f.approve(t, ctx, "pending")
	if err = h.rejectCode(canceled, pending); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Code(ctx, pending, f.now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("pending: %v", err)
	}
	token := f.issue(t, ctx, "active")
	if grants, err := h.currentGrants(ctx, g.Owner); err != nil || len(grants) != 1 {
		t.Fatalf("active: %v, %v", grants, err)
	}
	client.Name = "Replacement"
	h.v.clients[client.ID] = client
	if grants, err := h.currentGrants(ctx, g.Owner); err != nil || len(grants) != 0 {
		t.Fatalf("replaced: %v, %v", grants, err)
	}
	if err = h.rejectCode(canceled, storeHash("code-active")); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Token(ctx, token, f.now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("replay: %v", err)
	}
}

func TestConfirmedExchangeCanceledDuringRightsCheck(t *testing.T) {
	t.Parallel()
	ctx, f := openStore(t)
	g := f.intent.Grant
	cfg := localConfig()
	client := Client{ID: g.ClientID, Name: "App", RedirectURIs: []string{f.intent.RedirectURI}, Scopes: g.Scopes}
	cfg.Issuer, cfg.Audience, cfg.Clients, cfg.Now = g.Issuer, g.Audience, []Client{client}, func() time.Time { return f.now }
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	cfg.Rights = func(context.Context, panel.Principal) (Rights, error) {
		cancel()
		return Rights{Epoch: g.Epoch, Scopes: g.Scopes}, nil
	}
	server, err := NewServer(cfg, f.Store)
	if err != nil {
		t.Fatal(err)
	}
	h := routes{Server: server}
	raw, verifier := secret(), oauth2.GenerateVerifier()
	code := h.key(authCode, raw)
	f.intent.Registration = registration(client)
	f.intent.Challenge = oauth2.S256ChallengeFromVerifier(verifier)
	handle := f.start(t, ctx, "confirmed")
	if _, err = f.Decide(ctx, handle, g.Owner, code, f.now, g.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	token := storeHash("first")
	if _, err = f.Exchange(ctx, code, token, f.now, f.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code_verifier": {verifier}, authCode: {raw},
		clientParam: {g.ClientID}, redirectParam: {f.intent.RedirectURI},
	}
	req := httptest.NewRequestWithContext(request, http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	r := web.NewRequest(req).WithContext(request)
	r.Header.Set("Content-Type", formType)
	if res := h.issue(r); res.Status != http.StatusInternalServerError || request.Err() == nil {
		t.Fatalf("status %d", res.Status)
	}
	if _, err = f.Token(ctx, token, f.now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("canceled exchange: %v", err)
	}
}
