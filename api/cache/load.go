package cache

import (
	"context"
	"time"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
)

func (c *Cache) load(ctx context.Context, key Key, caller api.Identity) (Entry, error) {
	started := time.Now()
	live, err := c.cfg.Settings(ctx, c.cfg.Publication)
	if err != nil {
		return Entry{}, err
	}
	if live == nil || live.Disabled {
		return Entry{}, resource.ErrForbidden
	}
	rules := []*api.Restrictions{clone(live)}
	if live.RequireGrant {
		grant, err := c.grant(ctx, key.operation, caller)
		if err != nil {
			return Entry{}, err
		}
		rules = append(rules, clone(grant))
	}
	rights, err := c.cfg.Rights(ctx, key.operation, caller)
	if err != nil {
		return Entry{}, err
	}
	if rights.Limits == nil || rights.ObservedAt.IsZero() || rights.ObservedAt.After(time.Now()) {
		return Entry{}, resource.ErrForbidden
	}
	if rights.ObservedAt.Before(started) {
		started = rights.ObservedAt
	}
	until := started.Add(c.cfg.MaxAge)
	if !rights.ExpiresAt.IsZero() && rights.ExpiresAt.Before(until) {
		until = rights.ExpiresAt
	}
	return Entry{key: key, rules: append(rules, clone(rights.Limits)), observed: started, until: until}, nil
}

func (c *Cache) grant(ctx context.Context, op api.Operation, caller api.Identity) (*api.Restrictions, error) {
	if c.cfg.Grant == nil {
		return nil, resource.ErrForbidden
	}
	grant, err := c.cfg.Grant(ctx, c.cfg.Publication, caller)
	if err != nil {
		return nil, err
	}
	if grant == nil || grant.Operations == nil || op != api.Delete && len(grant.Fields[op]) == 0 {
		return nil, resource.ErrForbidden
	}
	if op == api.List && (grant.PageSize <= 0 || grant.Filters == nil || grant.Sorts == nil) {
		return nil, resource.ErrForbidden
	}
	return grant, nil
}
