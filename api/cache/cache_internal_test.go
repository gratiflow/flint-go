package cache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type item struct {
	ID   int64  `db:"id,pk"`
	Name string `db:"name"`
}

func (item) TableName() string { return "items" }

type singleEntry struct {
	mu    sync.Mutex
	value Entry
	found bool
}

// An intentionally imprecise cache returns its one previous entry for every key.
// The decision layer must reject a hit from any other caller or generation.
func (s *singleEntry) Get(context.Context, Key) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value, s.found, nil
}

func (s *singleEntry) Set(_ context.Context, _ Key, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value, s.found = entry, true
	return nil
}

func baseConfig(strategy Strategy) Config {
	cfg := Config{
		Strategy: strategy, Capacity: 4, Publication: "catalog", MaxAge: time.Minute,
		Settings: func(context.Context, string) (*api.Restrictions, error) {
			return &api.Restrictions{RequireGrant: true}, nil
		},
		Grant: func(context.Context, string, api.Identity) (*api.Restrictions, error) {
			return &api.Restrictions{
				Operations: []api.Operation{api.List, api.Detail}, Filters: []string{}, Sorts: []string{}, PageSize: 10,
				Fields: map[api.Operation][]string{api.List: {"id", "name"}, api.Detail: {"id", "name"}},
			}, nil
		},
		Rights: func(context.Context, api.Operation, api.Identity) (Rights, error) {
			return Rights{Limits: &api.Restrictions{}, ObservedAt: time.Now()}, nil
		},
	}
	if strategy == Custom {
		cfg.Store = &singleEntry{}
	}
	return cfg
}

func application(t *testing.T, cfg Config) (*laraveltest.Client, *Cache) {
	t.Helper()
	c, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	res := flint.Model(flint.Resource[item]{
		Key: "items", Title: "Items", ReadOnly: true, Scope: flint.AllRows[item],
		Authorize: func(context.Context, resource.Operation, *item) error { return nil },
		Fields:    []flint.Field{fields.Integer("id", "ID"), fields.Text("name", "Name")},
	})
	publication := api.Publication{
		Name: "catalog", Path: "/catalog", Resource: "items",
		List: []string{"id", "name"}, Detail: []string{"id", "name"}, Guest: []api.Operation{api.List},
		Authenticate: func(r *web.Request) (api.Identity, error) {
			if r.BearerToken() == "" || r.Header.Get("X-Revoked") != "" {
				return api.Identity{}, api.ErrUnauthenticated
			}
			credentialID := api.BearerID(r.BearerToken())
			if r.Header.Get("X-No-ID") != "" {
				credentialID = ""
			}
			return api.Identity{
				ApplicationID: r.Header.Get("X-Application"),
				Principal:     flint.Principal{Namespace: "clients", Subject: r.Header.Get("X-Owner")},
				CredentialID:  credentialID, Scopes: []string{r.Header.Get("X-Scope")},
			}, nil
		},
		Authorize: func(context.Context, api.Operation) error { return nil }, Decide: c.Decide,
	}
	other := publication
	other.Name, other.Path = "other", "/other"
	server, err := api.New(api.Config{Resources: []flint.Registration{res}, Publications: []api.Publication{publication, other}})
	if err != nil {
		t.Fatal(err)
	}
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{server}},
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	for _, sql := range []string{"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)", "INSERT INTO items VALUES (1,'Atlas')"} {
		if _, err := db.Exec(app.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return app.WithHeader("X-Owner", "alice").WithToken("fixture"), c
}

const path = "/api/catalog"

func TestDecisionIsIsolatedByApplication(t *testing.T) {
	cfg := baseConfig(Custom)
	cfg.Rights = func(_ context.Context, _ api.Operation, caller api.Identity) (Rights, error) {
		if caller.ApplicationID != "reader" {
			return Rights{}, resource.ErrForbidden
		}
		return Rights{Limits: &api.Restrictions{}, ObservedAt: time.Now()}, nil
	}
	app, _ := application(t, cfg)
	app.WithHeader("X-Application", "reader").GetJSON(path).AssertOK()
	app.WithHeader("X-Application", "other").GetJSON(path).AssertForbidden()
}

// Keep synthetic time local to the cache. Laravel's HTTP workers share a pool
// across requests, outside of synctest's clock.
func decisions(t *testing.T, cfg Config) func() error {
	t.Helper()
	c, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	caller := api.Identity{
		Principal:    flint.Principal{Namespace: "clients", Subject: "alice"},
		CredentialID: api.BearerID("fixture"),
	}
	key, err := c.generation.Load().key(api.List, caller)
	if err != nil {
		t.Fatal(err)
	}
	return func() error {
		rules, err := c.authenticated(t.Context(), key, caller)
		if err == nil && len(rules) == 0 || err != nil && len(rules) != 0 {
			t.Fatalf("rules=%v, err=%v", rules, err)
		}
		return err
	}
}

func TestMissedNotificationDoesNotExtendEarlierObservation(t *testing.T) {
	for _, strategy := range []Strategy{ARC, RCU, Custom} {
		t.Run(string(strategy), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := baseConfig(strategy)
				first := time.Now().Add(-55 * time.Second)
				offline := errors.New("provider offline")
				loads := 0
				cfg.Rights = func(context.Context, api.Operation, api.Identity) (Rights, error) {
					loads++
					if loads != 1 {
						return Rights{}, offline
					}
					return Rights{Limits: &api.Restrictions{}, ObservedAt: first}, nil
				}
				check := decisions(t, cfg)
				if err := check(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(4 * time.Second)
				if err := check(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Second)
				for range 2 {
					if err := check(); !errors.Is(err, offline) {
						t.Fatalf("stale response: %v", err)
					}
				}
				if loads != 3 {
					t.Fatalf("rights loads: got %d, want 3", loads)
				}
			})
		})
	}
}

func TestFreshnessIncludesSlowReadsAndAbsoluteExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := baseConfig(RCU)
		delayed := true
		cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
			if delayed {
				time.Sleep(time.Minute)
			}
			return &api.Restrictions{}, nil
		}
		var expires time.Time
		cfg.Rights = func(context.Context, api.Operation, api.Identity) (Rights, error) {
			return Rights{Limits: &api.Restrictions{}, ObservedAt: time.Now(), ExpiresAt: expires}, nil
		}
		check := decisions(t, cfg)
		if err := check(); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("slow source: %v", err)
		}
		delayed = false
		expires = time.Now().Add(5 * time.Second)
		if err := check(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		if err := check(); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("expired policy: %v", err)
		}
	})
}

func TestDecisionKeyAndLiveVerification(t *testing.T) {
	cfg := baseConfig(Custom)
	loads := 0
	cfg.Rights = func(context.Context, api.Operation, api.Identity) (Rights, error) {
		loads++
		if loads > 1 {
			return Rights{}, resource.ErrForbidden
		}
		return Rights{ObservedAt: time.Now(), Limits: &api.Restrictions{}}, nil
	}
	app, c := application(t, cfg)
	app.GetJSON(path).AssertOK()
	app.WithHeader("X-Revoked", "1").GetJSON(path).AssertUnauthorized()
	app.WithHeader("X-No-ID", "1").GetJSON(path).AssertForbidden()
	app.GetJSON(path).AssertOK()
	app.GetJSON("/api/other").AssertForbidden()
	app.GetJSON(path + "/1").AssertForbidden()
	app.WithHeader("X-Owner", "bob").GetJSON(path).AssertForbidden()
	app.WithToken("other").GetJSON(path).AssertForbidden()
	app.WithHeader("X-Scope", "limited").GetJSON(path).AssertForbidden()
	c.Invalidate()
	app.GetJSON(path).AssertForbidden()
	if loads != 6 {
		t.Fatalf("rights loads: got %d, want 6", loads)
	}
}

func TestGuestAlwaysUsesCurrentSettings(t *testing.T) {
	cfg := baseConfig(ARC)
	guest := []api.Operation{api.List}
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) {
		return &api.Restrictions{Guest: guest, RequireGrant: true}, nil
	}
	cfg.Grant = nil
	app, c := application(t, cfg)
	browser := app.NewBrowser()
	browser.GetJSON(path).AssertOK()
	app.GetJSON(path).AssertForbidden()
	guest = []api.Operation{}
	browser.GetJSON(path).AssertForbidden()
	c.Close()
	browser.GetJSON(path).AssertForbidden()
}

func TestInvalidationDuringRefreshNeverPublishesTheOldResult(t *testing.T) {
	for _, strategy := range []Strategy{ARC, RCU, Custom} {
		t.Run(string(strategy), func(t *testing.T) {
			cfg := baseConfig(strategy)
			entered, resume := make(chan struct{}), make(chan struct{})
			count := 0
			cfg.Rights = func(context.Context, api.Operation, api.Identity) (Rights, error) {
				count++
				if count == 1 {
					close(entered)
					<-resume
					return Rights{ObservedAt: time.Now(), Limits: &api.Restrictions{}}, nil
				}
				return Rights{}, resource.ErrForbidden
			}
			app, c := application(t, cfg)
			go func() {
				select {
				case <-t.Context().Done():
				case <-entered:
					c.Invalidate()
				}
				close(resume)
			}()
			app.GetJSON(path).AssertForbidden()
			app.GetJSON(path).AssertForbidden()
			if count != 2 {
				t.Fatalf("expected two fresh checks, got %d", count)
			}
		})
	}
}

func TestIncompleteResultsNeverAuthorizeOrPopulateCache(t *testing.T) {
	cfg := baseConfig(ARC)
	var settings, grant *api.Restrictions
	var rights Rights
	cfg.Settings = func(context.Context, string) (*api.Restrictions, error) { return settings, nil }
	cfg.Grant = func(context.Context, string, api.Identity) (*api.Restrictions, error) { return grant, nil }
	cfg.Rights = func(context.Context, api.Operation, api.Identity) (Rights, error) { return rights, nil }
	app, c := application(t, cfg)
	app.GetJSON(path).AssertForbidden()
	app.NewBrowser().GetJSON(path).AssertForbidden()
	settings = &api.Restrictions{RequireGrant: true}
	app.GetJSON(path).AssertForbidden()
	grant = &api.Restrictions{
		Operations: []api.Operation{api.List}, Filters: []string{}, PageSize: 1,
		Fields: map[api.Operation][]string{api.List: {"id"}},
	}
	rights = Rights{ObservedAt: time.Now(), Limits: &api.Restrictions{}}
	app.GetJSON(path).AssertForbidden()
	grant.Sorts = []string{}
	rights.Limits = nil
	app.GetJSON(path).AssertForbidden()
	rights.Limits = &api.Restrictions{}
	rights.ObservedAt = time.Time{}
	app.GetJSON(path).AssertForbidden()
	rights.ObservedAt = time.Now().Add(time.Hour)
	app.GetJSON(path).AssertForbidden()
	rights.ObservedAt = time.Now()
	app.GetJSON(path).AssertOK().AssertDontSee("Atlas")
	grant.Fields[api.List][0] = "name"
	app.GetJSON(path).AssertOK().AssertDontSee("Atlas")
	c.Invalidate()
	app.GetJSON(path).AssertOK().AssertJSONPath("items.0.name", "Atlas")
	c.Invalidate()
	grant = nil
	app.GetJSON(path).AssertForbidden().AssertDontSee("Atlas")
}

func TestEndpointCacheRequiresCompleteGrantForExactOperation(t *testing.T) {
	const (
		price api.Operation = "custom-read.price"
		stock api.Operation = "custom-read.stock"
	)
	cfg := baseConfig(Custom)
	grant := &api.Restrictions{
		Operations: []api.Operation{price, api.Trash, api.Restore},
		Fields:     map[api.Operation][]string{price: {"name"}, stock: {"id"}, api.Trash: {"id"}},
	}
	cfg.Grant = func(context.Context, string, api.Identity) (*api.Restrictions, error) { return grant, nil }
	c, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	caller := api.Identity{Principal: flint.Principal{Namespace: "clients", Subject: "alice"}, CredentialID: "reader"}
	check := func(op api.Operation, want error) {
		t.Helper()
		key, err := c.generation.Load().key(op, caller)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := c.authenticated(t.Context(), key, caller)
		if !errors.Is(err, want) || want != nil && len(rules) != 0 {
			t.Fatalf("operation %q: rules=%v, err=%v, want %v", op, rules, err, want)
		}
		if want == nil && (len(rules) != 3 || !rules[1].Covers(op)) {
			t.Fatalf("operation %q: missing grant in %v", op, rules)
		}
	}
	check(price, nil)
	// The custom store returns the price entry even on an unrelated lookup.
	check(stock, resource.ErrForbidden)
	check(api.Restore, resource.ErrForbidden)
	check(api.Trash, resource.ErrForbidden)
	grant.Operations = append(grant.Operations, stock)
	grant.Fields[api.Restore] = []string{"$operation"}
	grant.PageSize = 2
	check(stock, nil)
	check(api.Restore, nil)
	check(api.Trash, nil)
}

func TestInvalidConfiguration(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no publication": func(c *Config) { c.Publication = "" },
		"no settings":    func(c *Config) { c.Settings = nil },
		"no rights":      func(c *Config) { c.Rights = nil },
		"no budget":      func(c *Config) { c.MaxAge = 0 },
		"unbounded":      func(c *Config) { c.Capacity = 0 },
		"no store":       func(c *Config) { c.Strategy = Custom },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := baseConfig(ARC)
			change(&cfg)
			c, err := New(t.Context(), cfg)
			if c != nil {
				c.Close()
			}
			if err == nil || c != nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

func TestGuestRightsAreLiveAndBounded(t *testing.T) {
	cfg := baseConfig(Custom)
	cfg.Grant = nil
	var store singleEntry
	cfg.Store = &store
	var rightsErr error
	rights := Rights{ObservedAt: time.Now(), Limits: &api.Restrictions{
		Fields: map[api.Operation][]string{api.List: {"id"}},
	}}
	cfg.Rights = func(ctx context.Context, op api.Operation, id api.Identity) (Rights, error) {
		if op != api.List || api.PublicationName(ctx) != cfg.Publication || id.Principal.Valid() || id.CredentialID != "" {
			return Rights{}, resource.ErrForbidden
		}
		return rights, rightsErr
	}
	app, _ := application(t, cfg)
	guest := app.NewBrowser()
	guest.GetJSON(path).AssertOK().AssertJSONPath("items.0.id", "1").AssertJSONMissingPath("items.0.name")
	rights.Limits = &api.Restrictions{Disabled: true}
	guest.GetJSON(path).AssertForbidden()
	rights.Limits = &api.Restrictions{}
	guest.GetJSON(path).AssertOK().AssertSee("Atlas")
	rightsErr = access.ErrUnavailable
	guest.GetJSON(path).AssertStatus(503)
	rightsErr = nil
	rights.ObservedAt = time.Time{}
	guest.GetJSON(path).AssertForbidden()
	rights.ObservedAt = time.Now().Add(time.Hour)
	guest.GetJSON(path).AssertForbidden()
	rights.ObservedAt = time.Now().Add(-cfg.MaxAge)
	guest.GetJSON(path).AssertForbidden()
	rights.ObservedAt, rights.ExpiresAt = time.Now(), time.Now()
	guest.GetJSON(path).AssertForbidden()
	if _, found, _ := store.Get(t.Context(), Key{}); found {
		t.Fatal("guest decision was cached")
	}
}
