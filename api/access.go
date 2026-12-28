package api

import (
	"context"
	"errors"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/auth"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

// ErrUnauthenticated signals missing, expired or rejected credentials.
var ErrUnauthenticated = errors.New("api: unauthenticated")

type (
	requestKey   struct{}
	requestState struct {
		name     string
		visitor  string
		identity Identity
	}
)

// PublicationName lets model scopes distinguish audiences without inspecting URLs.
func PublicationName(ctx context.Context) string {
	state, _ := ctx.Value(requestKey{}).(requestState)
	return state.name
}

// Current returns the verified caller. It reports false for a guest.
func Current(ctx context.Context) (Identity, bool) {
	state, ok := ctx.Value(requestKey{}).(requestState)
	return state.identity, ok && state.identity.Principal.Valid()
}

func (e endpoint) admit(r *web.Request) (context.Context, endpoint, error) {
	if accesscheck.From(r.Context()) != nil {
		return nil, e, resource.ErrForbidden
	}
	ctx := panel.WithPrincipal(r.Context(), panel.Principal{})
	state := requestState{name: e.publication.Name}
	ctx = context.WithValue(ctx, requestKey{}, state)
	if e.ext.freshAccess() {
		ctx = withFreshDecision(ctx)
	}
	requireGrant, err := e.liveSettings(ctx)
	if err != nil {
		return ctx, e, err
	}
	p := e.publication
	if slices.Contains(p.Guest, e.operation) && len(r.Header.Values("Authorization")) == 0 &&
		(p.HasCredentials == nil || !p.HasCredentials(r.WithContext(ctx))) {
		if auth.ID(ctx) != "" {
			return ctx, e, ErrUnauthenticated
		}
		return e.admitGuest(r.WithContext(ctx), state)
	}
	return e.admitIdentity(ctx, r, state, requireGrant)
}

func (e *endpoint) liveSettings(ctx context.Context) (bool, error) {
	if e.settings == nil {
		return false, nil
	}
	rules, err := e.settings(ctx, e.publication.Name)
	if err != nil {
		return false, err
	}
	if rules == nil {
		return false, resource.ErrForbidden
	}
	return rules.RequireGrant, e.narrow(rules)
}

func (e endpoint) admitIdentity(
	ctx context.Context, r *web.Request, state requestState, requireGrant bool,
) (context.Context, endpoint, error) {
	p := e.publication
	if len(r.Header.Values("Authorization")) > 1 || p.Authenticate == nil || p.Authorize == nil {
		return ctx, e, ErrUnauthenticated
	}
	identity, err := p.Authenticate(r.WithContext(ctx))
	if err != nil {
		return ctx, e, err
	}
	return e.admitVerified(ctx, identity, state, requireGrant)
}

func (e endpoint) admitVerified(
	ctx context.Context, identity Identity, state requestState, requireGrant bool,
) (context.Context, endpoint, error) {
	p := e.publication
	var err error
	if !matchesPrincipal(ctx, identity.Principal) {
		return ctx, e, ErrUnauthenticated
	}
	state.identity = identity
	ctx = panel.WithPrincipal(context.WithValue(ctx, requestKey{}, state), identity.Principal)
	if err = e.credentialPolicy(ctx, identity, requireGrant); err != nil {
		return ctx, e, err
	}
	if p.BindAccess != nil {
		ctx, err = p.BindAccess(ctx)
		if err != nil {
			return nil, e, err
		}
		if ctx == nil {
			return nil, e, resource.ErrForbidden
		}
		principal, _ := panel.PrincipalFrom(ctx)
		if principal != identity.Principal || !matchesPrincipal(ctx, principal) || PublicationName(ctx) != state.name ||
			e.ext.freshAccess() && !RequiresFreshDecision(ctx) {
			return nil, e, resource.ErrForbidden
		}
	}
	return e.authorize(ctx)
}

// A resource policy may also read auth.ID. Never present it with two
// different callers, even if their numeric IDs happen to be identical.
func matchesPrincipal(ctx context.Context, verified panel.Principal) bool {
	id := auth.ID(ctx)
	return verified.Valid() && (id == "" || verified == (panel.Principal{Namespace: panel.LaravelNamespace, Subject: id}))
}

func (e *endpoint) credentialPolicy(ctx context.Context, identity Identity, requireGrant bool) error {
	if err := e.narrow(identity.Restrictions); err != nil || !requireGrant {
		return err
	}
	if e.grant == nil || identity.CredentialID == "" {
		return resource.ErrForbidden
	}
	grant, err := e.grant(ctx, e.publication.Name, identity)
	if err != nil {
		return err
	}
	if !grant.Covers(e.operation) {
		return resource.ErrForbidden
	}
	return e.narrow(grant)
}

func (e endpoint) actor(ctx context.Context) audit.Actor {
	caller, ok := Current(ctx)
	if !ok {
		return audit.Actor{Namespace: "guest", Subject: e.publication.Name, Kind: "guest"}
	}
	actor := audit.Actor{Namespace: caller.Principal.Namespace, Subject: caller.Principal.Subject, Kind: "user"}
	switch caller.Principal.Namespace {
	case panel.AdminNamespace:
		actor.Kind = "admin"
	case ServiceNamespace:
		actor.Kind = "service"
	}
	if caller.ApplicationID != "" {
		actor.Kind = "delegated"
	}
	return actor
}

func (e endpoint) authorize(ctx context.Context) (context.Context, endpoint, error) {
	if e.journal != nil {
		ctx = laravelmodel.WithJournal(ctx, e.journal, e.actor(ctx), audit.API)
	}
	if e.operation != List && e.operation != Detail && !e.ext.readOnly() {
		if !accesscheck.AllowsMutation(ctx) {
			return ctx, e, resource.ErrForbidden
		}
		ctx = laravelmodel.WithAPIMutation(ctx)
	}
	if laravelmodel.RequiresAccessDecision(e.model) && accesscheck.From(ctx) == nil {
		return ctx, e, resource.ErrForbidden
	}
	if e.publication.Decide != nil {
		if err := e.decision(ctx); err != nil {
			return ctx, e, err
		}
	}
	if e.publication.Authorize != nil {
		return ctx, e, e.publication.Authorize(ctx, e.operation)
	}
	return ctx, e, nil
}

func (e *endpoint) decision(ctx context.Context) error {
	caller, authenticated := Current(ctx)
	rules, err := e.publication.Decide(ctx, e.operation, caller)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return resource.ErrForbidden
	}
	for _, rule := range rules {
		if rule == nil {
			return resource.ErrForbidden
		}
		if err := e.narrow(rule); err != nil {
			return err
		}
	}
	if !authenticated && !slices.Contains(e.publication.Guest, e.operation) {
		return resource.ErrForbidden
	}
	return nil
}

func intersect[T comparable](ceiling, limit []T) []T {
	if limit == nil {
		return ceiling
	}
	var out []T
	for _, v := range ceiling {
		if slices.Contains(limit, v) {
			out = append(out, v)
		}
	}
	return out
}

func (e *endpoint) narrow(rules *Restrictions) error {
	if rules == nil {
		return nil
	}
	if rules.Disabled || rules.PageSize < 0 || rules.Operations != nil && !slices.Contains(rules.Operations, e.operation) {
		return resource.ErrForbidden
	}
	p := &e.publication
	p.Guest = intersect(p.Guest, rules.Guest)
	keys, present := rules.Fields[e.operation]
	if present && len(keys) == 0 {
		return resource.ErrForbidden
	}
	switch e.operation {
	case List, Detail:
		return e.narrowRead(rules, keys)
	case Create:
		p.Create = intersect(p.Create, keys)
		if len(p.Create) == 0 {
			return resource.ErrForbidden
		}
	case Update:
		p.Update = intersect(p.Update, keys)
		if len(p.Update) == 0 {
			return resource.ErrForbidden
		}
	case Delete:
	default:
		return e.narrowEndpoint(rules, keys)
	}
	return nil
}

func (e *endpoint) narrowRead(rules *Restrictions, keys []string) error {
	p := &e.publication
	spec := laravelmodel.ReadSpec{Key: p.Resource}
	if e.operation == Detail {
		p.Detail = intersect(p.Detail, keys)
		if len(p.Detail) == 0 {
			return resource.ErrForbidden
		}
		spec.Detail = p.Detail
	} else {
		p.List = intersect(p.List, keys)
		if len(p.List) == 0 {
			return resource.ErrForbidden
		}
		e.limitQuery(rules)
		spec = p.spec()
		spec.Detail = nil
	}
	plan, err := laravelmodel.CompileAPIRead(e.model, spec)
	if err != nil {
		return resource.ErrForbidden
	}
	e.plan = plan
	return nil
}

func (e *endpoint) limitQuery(rules *Restrictions) {
	p := &e.publication
	queryFields := slices.Clone(p.List)
	if slices.ContainsFunc(e.model.Definition().Fields, func(f resource.Field) bool {
		return f.Searchable && slices.Contains(p.List, f.Key)
	}) {
		queryFields = append(queryFields, resource.Search)
	}
	p.Filters = intersect(intersect(p.Filters, rules.Filters), queryFields)
	p.Sorts = intersect(intersect(p.Sorts, rules.Sorts), p.List)
	if rules.PageSize > 0 {
		p.PageSize = min(p.PageSize, rules.PageSize)
	}
}

// AccessDecision supplies resolved grants for a standalone host. Grants and
// Check must refer to the same verified caller and permission snapshot.
type AccessDecision interface {
	Grants(ctx context.Context, key string) ([]access.ScopeRef, error)
	Check(ctx context.Context, key string, scopes ...access.ScopeRef) error
}

// WithAccess attaches a host's verified decision in Publication.BindAccess.
// A nil decision is rejected by the publication before running any operation.
func WithAccess(ctx context.Context, decision AccessDecision) context.Context {
	if decision == nil {
		return nil
	}
	return accesscheck.Bind(ctx, decision)
}
