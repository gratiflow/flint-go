# Publish a resource as a REST API

Use `github.com/gratiflow/flint-go/api` to expose selected operations on Laravel Go's stateless router. A panel registration alone exposes no REST routes. The [Starter example](../examples/starter/bootstrap/resource_api.go) publishes a seller list using the same field declarations as the panel.

## Run without a panel

Start with the host's `laravel.Options`, database driver and model. Define a `flint.Resource` named `products` with an integer revision column, an editable `stock` field and a searchable, sortable `name`. Its `Scope` must constrain the storefront to published products and partners to their own rows. Use `api.PublicationName(ctx)` and `api.Current(ctx)` in those policies. Reject unexpected callers in `Authorize` and check changes in the model's write hooks.

```go
publications := []api.Publication{
    {
        Name: "storefront", Resource: "products", Path: "/shop/products",
        List: []string{"id", "name"}, Detail: []string{"name"},
        Guest: []api.Operation{api.List, api.Detail},
        Sorts: []string{"name"}, Filters: []string{resource.Search}, PageSize: 20,
    },
    {
        Name: "partner", Resource: "products", Path: "/partner/products",
        List: []string{"id", "name", "stock"}, Detail: []string{"stock"},
        Update: []string{"stock"},
        Authenticate: api.LaravelToken,
        Authorize: func(ctx context.Context, op api.Operation) error {
            scope := "stock:read"
            if op == api.Update {
                scope = "stock:write"
            }
            if auth.TokenCan(ctx, scope) {
                return nil
            }
            return resource.ErrForbidden
        },
    },
}
server, err := api.New(api.Config{
    Resources: []flint.Registration{flint.Model(products)},
    Publications: publications,
})
if err != nil {
    return err
}
options.Packages = append(options.Packages, server)
```

Pass the options to the usual Laravel Go application. This server registers no admin routes, Inertia pages, workers or client assets. To run both in one process, register the panel separately. The host retains its own routes. Omit a publication to remove its routes or use separate configurations per process. See [the executable HTTP examples](../api/http_test.go).

| Request | Contract |
| --- | --- |
| `GET /api/shop/products?search=tea&sort=-name&page=1&pageSize=10&fields=name` | Returns `items`, `page`, `pageSize` and `hasNext`. Use `filter[status]=active` only if the resource and publication allow this field. |
| `GET /api/partner/products/42` | Returns `data` and the current `revision` for a versioned record. |
| `PATCH /api/partner/products/42` | Send JSON `{"values":{"stock":8},"revision":"3"}`. Reload on a 409 conflict. |
| `POST` on a collection with `Create` | Send JSON with `values`. Success returns the ID and, when available, the revision. |
| `DELETE` on a record with `Delete: true` | Send the quoted revision in `If-Match`. Success returns 204. |

Paths are relative to Laravel's API prefix. Update and delete require a revision column. A response formatter in `Respond` receives only the projected success result. Search and sorting stop at the declared list fields. When read permissions vary per record the compiler rejects filters and sorting, since the database would otherwise evaluate hidden values. Use a SQL scope to exclude unavailable rows before pagination. A rejected row policy fails the page.

The API and its settings manager both default to 25 rows per page. Set `Publication.PageSize` for each audience. Changing the page size in the panel does not change the limit for an existing API credential.

## Personal API tokens for independent administrators and Laravel Go users

For host accounts, configure `auth.Session[models.User]{}`, `m.Tokens = true` and Laravel's `personal_access_tokens` migration. `api.LaravelToken` requires a token verified by the native guard. Browser cookies cannot replace one. Existing tokens, expiration, scopes and revocation remain with Laravel Go. Keep the current account and object checks in your own policies.

For independent administrators, add this module to the panel together with `adminauth.Module`, settings and access control. Supply `Management.Authorize` if you use your own permission system. Omit `Management` for personal settings alone.

```go
scopes := []apitokens.Scope{{Key: "catalog:read", Label: "Read catalog"}}
personal := apitokens.IndependentModule(apitokens.Config{
    Scopes: scopes, Management: &apitokens.ManagementConfig{},
})
```

Run the host migrations and rebuild both clients. In the same process use `Authenticate: api.Bearer(panel.VerifyAdminToken)` and `BindAccess: panel.BindResourceAccess` to apply fresh staff and resource permissions. Check the required scope in `Authorize`. In a separate process adapt `apitokens.VerifyAdminToken(ctx, raw, verifier)` through `api.Bearer`. Set `apitokens.AdminVerifier` to the matching table prefix, security policy, scopes and a live admission callback. Use `api.WithAccess` in `BindAccess` for a host-supplied grant decision. Models with scoped RBAC require a decision. Keep account namespace and subject together.

Choose **Settings → Personal settings → API tokens** to create or revoke your own token. Independent tokens require explicit scopes and a finite lifetime. Confirm with your current credentials and any required second factor or a fresh supported SSO login. Copy the secret once. Project settings offer separate metadata and revocation screens for administrator tokens and [host user tokens](host-application.md). A manager cannot issue another user's secret. Disabling these screens leaves the host's routes and data intact.

![Personal token issuance in React](starter-api-tokens-react.png)

![Administrator token management in Vue](starter-admin-api-tokens-vue.png)

A guest operation requires an explicit entry in `Guest`. For a public submission form enable only `Create`, supply its allowed fields and omit list and detail. An `Authorization` header always selects authentication. If the host accepts other credentials, set `HasCredentials` to detect their presence, including empty and malformed values. For example, return `len(r.Header.Values("X-API-Key")) > 0`. Check the actual value in `Authenticate` and reject ambiguous sources. Failed authentication cannot fall back to guest access. When Laravel has already identified a user, the verified principal must match that user in both namespace and ID. If configured, `Authorize` also runs for guests. Enforce request limits in the host.

## Manage publications from the panel

For code-only configuration, omit `Settings`. To allow live editing, import `github.com/gratiflow/flint-go/api/settings` and pass the same declarations to both processes.

```go
manager, err := settings.New(settings.Config{
    Publications: publications,
    Editable: map[string][]string{
        "storefront": {settings.Disabled, settings.List, settings.PageSize},
    },
    Authorize: authorizeManagers,
})
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, manager.Migration())
```

Run migrations, then call `manager.Seed(ctx)` from a trusted command and check its error. Register `manager.Resource()` with the panel's CRUD resources. Pass `Settings: manager.Settings` to `api.New`. The example lets an authorized manager disable the storefront, narrow fields and lower the page size. Use `manager.ReadForUpdate` and `manager.Update` for revision-checked changes from Go. See [settings options and examples](../api/settings/README.md).

For authenticated requests to a managed publication, set `Grant: manager.Grant` on `api.Config`. A trusted operator must call `manager.Enroll(ctx, name, identity)` at issuance or explicit enrollment. The verified identity includes a principal and `CredentialID`. Both built-in token adapters derive it with `api.BearerID(raw)`. Never store the raw value. Enrollment fixes the maximum permissions for this credential. Widening live settings does not expand them. Use `manager.RevokeGrant` to end that enrollment. Guest operations still use the current public policy.

The API reads committed rules on every request. A missing managed row or unavailable store blocks the request. Stored restrictions and the caller's `Identity.Restrictions` can only narrow the Go declaration. A nil list inherits its ceiling. An empty list grants nothing. Remove the settings screen independently of the reader to retain existing restrictions. A host can replace the reader with its own `api.Config.Settings` function.

## Optional access caches

Direct checks are the default. A separate process reads the committed rules on its next request, even if a notification was lost. When delayed revocation is acceptable, configure one `github.com/gratiflow/flint-go/api/cache` instance per publication. Choose `cache.ARC`, `cache.RCU` or `cache.Custom`. Supply authoritative settings, a grant reader for managed credentials, and a rights callback that reports the oldest observation used. Assign `publication.Decide = decisions.Decide` and call `decisions.Close()` on shutdown. Keep `Authenticate` and `Authorize` on each request.

The earliest upstream observation starts the `MaxAge` window. An earlier absolute expiry still applies. A stale result cannot authorize a request if refresh fails. Invalidation can shorten the window. Work already in progress may finish.

See the [cache configuration example](../api/cache/README.md) for the lifetime of decisions and custom storage requirements.
