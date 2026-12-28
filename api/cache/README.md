# Bounded caching for one API publication

By default the API checks access directly. Keep `api.Config.Settings` and `api.Config.Grant` on the authoritative source and leave `Publication.Decide` unset when the next request must reflect a committed revocation.

Use `github.com/gratiflow/flint-go/api/cache` only when the host accepts a specific delay. Each instance belongs to one publication and one authority. The example uses the [settings manager](../settings/README.md) and the host's `readRights` function, which reads current permissions directly and returns limits, an optional absolute expiry and an error.

```go
decisions, err := cache.New(appCtx, cache.Config{
    Publication: catalog.Name,
    MaxAge: 15 * time.Second,
    Strategy: cache.ARC,
    Capacity: 1024,
    Settings: manager.Settings,
    Grant: manager.Grant,
    Rights: func(ctx context.Context, op api.Operation, caller api.Identity) (cache.Rights, error) {
        started := time.Now()
        limits, expiry, err := readRights(ctx, op, caller)
        if err != nil {
            return cache.Rights{}, err
        }
        return cache.Rights{Limits: limits, ObservedAt: started, ExpiresAt: expiry}, nil
    },
})
if err != nil {
    return err
}
defer decisions.Close() // Keep this scope alive until the server stops.
catalog.Decide = decisions.Decide
server, err := api.New(api.Config{
    Resources: registrations,
    Publications: []api.Publication{catalog},
})
if err != nil {
    return err
}
options.Packages = append(options.Packages, server)
```

Here the cache supplies settings and grants for the single publication. If you also configure global `api.Config.Settings` and `Grant`, those checks still run on every request and all restrictions intersect. Keep direct checks for any other managed publications.

For a publication managed entirely in Go, omit `Grant` and explicitly supply empty settings.

```go
Settings: func(context.Context, string) (*api.Restrictions, error) {
    return &api.Restrictions{}, nil
},
```

## What expires

File operations, imports, exports and jobs bypass cached approvals. The
adapter reads the current settings, grants and rights for these requests,
including job execution and retrieval. Honor `api.RequiresFreshDecision(ctx)`
in custom providers and consult the authoritative source.

- The deadline is the earliest of the first local read plus `MaxAge`, `Rights.ObservedAt` plus `MaxAge`, and any nonzero `Rights.ExpiresAt`. A hit never moves it. Include the oldest observation across upstream permission caches in `ObservedAt`. Use the earliest expiration across their decisions. If either is unknown for a time-limited grant, return an error.
- `Settings` and `Grant` must read authoritative state directly. A managed publication requires a complete credential grant. Supply a non-nil `Rights.Limits`, using `&api.Restrictions{}` only when no further restriction applies. A missing or future observation, an expired decision or a failed refresh blocks access. Stale data cannot serve as a fallback.
- The host still verifies the credential, expiration and MFA on every request. `BindAccess`, `Authorize` and resource policies remain live. Check external roles there directly or include them in the timestamped rights decision. Other caches in those callbacks need their own freshness checks. Keep request-specific checks such as IP and row policies outside the cache.
- Guests read settings and rights on every request with a zero identity. The same freshness deadlines apply. Guests never load a credential grant or use the decision store. Authenticated keys include the publication instance, operation, owner namespace and subject, opaque credential ID, scopes and identity restrictions. Use a stable `CredentialID` from the trusted verifier. The cache stores digests and restrictions, never raw credentials or requests.

Call `decisions.Invalidate()` after a change and on notifications in each process. It retires earlier entries and prevents concurrent loads from repopulating the new generation. A process that misses the notification still enforces the deadline without Redis. Invalidation does not cancel requests already admitted.

## Storage

Use `cache.ARC` for adaptive eviction or `cache.RCU` for immutable snapshots with lock-free reads. Both require a positive `Capacity` in entries. RCU copies the snapshot on writes and evicts the earliest deadline at capacity. For `cache.Custom`, supply a concurrency-safe, bounded `cache.Store`. Its opaque keys and entries are local to the process. Store errors deny the request. The host owns cleanup of a custom store. Cancel the application context or call `Close` to stop the built-in worker.
