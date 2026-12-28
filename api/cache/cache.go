// Package cache adds an optional, bounded freshness window to one REST
// publication. Verification of the credential itself stays on every request.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

// Config applies to one named publication and one source of authority.
// Settings and Grant must read authoritative data on a miss. Rights must
// report the earliest observation it used, including any upstream cache.
type Config struct {
	Publication string
	MaxAge      time.Duration
	Strategy    Strategy
	Capacity    int
	Store       Store
	Settings    func(context.Context, string) (*api.Restrictions, error)
	Grant       func(context.Context, string, api.Identity) (*api.Restrictions, error)
	Rights      func(context.Context, api.Operation, api.Identity) (Rights, error)
}

// Rights is a verified host policy result. Limits and ObservedAt are required.
// ExpiresAt optionally imposes an earlier absolute deadline.
type Rights struct {
	Limits     *api.Restrictions
	ObservedAt time.Time
	ExpiresAt  time.Time
}

// Cache is safe for concurrent use. The host owns Close and invalidation.
type Cache struct {
	cfg        Config
	generation atomic.Pointer[generation]
	cancel     context.CancelFunc
	stopping   <-chan struct{}
	done       <-chan struct{}
}

type generation struct{ publication string }

// Key is an opaque, comparable, process-local decision key.
type Key struct {
	generation  *generation
	operation   api.Operation
	owner       string
	credential  [32]byte
	permissions [32]byte
}

// Entry is an immutable decision bound to one key and its original deadline.
type Entry struct {
	key      Key
	rules    []*api.Restrictions
	observed time.Time
	until    time.Time
}

// New starts a publication cache tied to ctx. A nonpositive MaxAge is
// invalid. Leave Publication.Decide unset to use direct checks only.
func New(ctx context.Context, cfg Config) (*Cache, error) {
	if ctx == nil || cfg.MaxAge <= 0 || cfg.Settings == nil || cfg.Rights == nil ||
		len(cfg.Publication) > 64 || !identifier.Module.MatchString(cfg.Publication) {
		return nil, errors.New("api cache: a publication, positive max age, settings and rights are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	c := &Cache{cfg: cfg, cancel: cancel, stopping: life.Done()}
	c.Invalidate()
	if err := c.start(life); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Close denies further decisions and waits for the built-in store worker.
// The host remains responsible for the lifetime of a custom Store.
func (c *Cache) Close() {
	c.cancel()
	if c.done != nil {
		<-c.done
	}
}

// Invalidate drops the entire publication logically. Loads already in
// flight cannot install results into the new generation.
func (c *Cache) Invalidate() {
	c.generation.Store(&generation{publication: c.cfg.Publication})
}

// Decide implements api.Publication.Decide. Guest settings and rights are always live.
// The cache stores no requests, authentication results or bearer tokens.
func (c *Cache) Decide(ctx context.Context, op api.Operation, caller api.Identity) ([]*api.Restrictions, error) {
	gen := c.generation.Load()
	if gen == nil || api.PublicationName(ctx) != gen.publication || !c.active(ctx, gen) {
		return nil, resource.ErrForbidden
	}
	if caller.Principal == (panel.Principal{}) && caller.CredentialID == "" {
		key := Key{generation: gen, operation: op}
		entry, err := c.load(ctx, key, caller)
		if err != nil {
			return nil, err
		}
		if !c.active(ctx, gen) || !entry.valid(key, time.Now()) {
			return nil, resource.ErrForbidden
		}
		return entry.rules, nil
	}
	key, err := gen.key(op, caller)
	if err != nil {
		return nil, err
	}
	return c.authenticated(ctx, key, caller)
}

func (c *Cache) authenticated(ctx context.Context, key Key, caller api.Identity) ([]*api.Restrictions, error) {
	gen := key.generation
	var entry Entry
	var ok bool
	var err error
	fresh := api.RequiresFreshDecision(ctx)
	if !fresh {
		entry, ok, err = c.cfg.Store.Get(ctx, key)
		if err != nil {
			return nil, err
		}
	}
	hit := ok && entry.valid(key, time.Now())
	if !hit {
		entry, err = c.load(ctx, key, caller)
		if err != nil {
			return nil, err
		}
		if !c.active(ctx, gen) || !entry.valid(key, time.Now()) {
			return nil, resource.ErrForbidden
		}
	}
	if !fresh && !hit {
		if err = c.cfg.Store.Set(ctx, key, entry); err != nil {
			return nil, err
		}
	}
	if !c.active(ctx, gen) || !entry.valid(key, time.Now()) {
		return nil, resource.ErrForbidden
	}
	out := make([]*api.Restrictions, len(entry.rules))
	for i, rule := range entry.rules {
		out[i] = clone(rule)
	}
	return out, nil
}

func (c *Cache) active(ctx context.Context, gen *generation) bool {
	select {
	case <-c.stopping:
		return false
	default:
		return ctx.Err() == nil && c.generation.Load() == gen
	}
}

func (g *generation) key(op api.Operation, id api.Identity) (Key, error) {
	if !id.Principal.Valid() || strings.TrimSpace(id.CredentialID) == "" {
		return Key{}, resource.ErrForbidden
	}
	permissions, err := json.Marshal(struct {
		Application string            `json:"application"`
		Scopes      []string          `json:"scopes"`
		Limits      *api.Restrictions `json:"limits"`
	}{id.ApplicationID, id.Scopes, id.Restrictions})
	if err != nil {
		return Key{}, err
	}
	return Key{
		generation: g, operation: op, owner: panel.PreferenceKey(id.Principal),
		credential: sha256.Sum256([]byte(id.CredentialID)), permissions: sha256.Sum256(permissions),
	}, nil
}

func (e Entry) valid(key Key, now time.Time) bool {
	return e.key == key && len(e.rules) > 0 && !now.Before(e.observed) && now.Before(e.until)
}

func clone(r *api.Restrictions) *api.Restrictions {
	out := *r
	out.Guest = slices.Clone(r.Guest)
	out.Operations = slices.Clone(r.Operations)
	out.Filters = slices.Clone(r.Filters)
	out.Sorts = slices.Clone(r.Sorts)
	if r.Fields != nil {
		out.Fields = make(map[api.Operation][]string, len(r.Fields))
		for op, fields := range r.Fields {
			out.Fields[op] = slices.Clone(fields)
		}
	}
	return &out
}
