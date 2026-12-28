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

For ordinary CRUD routes, Laravel Go matches a static path such as `GET /articles/featured` before `GET /articles/{id}` in either registration order. The static publication's access rules apply even if they deny the request. Flint rejects same-method overlaps between an extended endpoint and another publication at startup.

The API returns 403 for `access.ErrDenied` and 503 for `access.ErrUnavailable`. Return a non-nil response from `Respond`. A nil result produces a generic 500 after the operation has run.

For JSON writes, send a single `Content-Type: application/json` header and at most 1 MiB. Property names are case-sensitive and must be unique. Omit revisions on create. For updates, use `revision`, a quoted `If-Match`, or both with matching values. Delete requires `If-Match`. Invalid input format returns 400, stale revisions return 409 and validation errors return 422.

Before the first bulk update hook, Flint checks every selected field on every record, including relationships. These writes cannot declare `Gallery` or `ActionFile` fields.

REST lists, including relations and trash, fetch one extra row to compute `hasNext` when the panel uses counted pagination. The API skips the total count. Bulk commands lock the selected IDs together, then recheck each write after any preceding hooks.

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

Run the host migrations and rebuild both clients. In the same process use `Authenticate: api.Bearer(panel.VerifyAdminToken)` and `BindAccess: panel.BindResourceAccess` to apply fresh staff and resource permissions. Configure Access or an explicit `flint.Config.Authorize` policy for this binding. If independent login is the only panel module providing admission, omit `BindAccess` and check resource access in the host. Check the required scope in `Authorize`. In a separate process adapt `apitokens.VerifyAdminToken(ctx, raw, verifier)` through `api.Bearer`. Set `apitokens.AdminVerifier` to the matching table prefix, security policy, scopes and a live admission callback. Use `api.WithAccess` in `BindAccess` for a host-supplied grant decision. Models with scoped RBAC require a decision. Keep account namespace and subject together.

Choose **Settings → Personal settings → API tokens** to create or revoke your own token. Independent tokens require explicit scopes and a finite lifetime. Confirm with your current credentials and any required second factor or a fresh supported SSO login. Copy the secret once. Project settings offer separate metadata and revocation screens for administrator tokens and [host user tokens](host-application.md). A manager cannot issue another user's secret. Disabling these screens leaves the host's routes and data intact.

For independent administrator tokens and local MCP keys, Flint records whether the confirmation actually included a second factor. With fresh SSO the evidence comes from the provider. If you used a development build that recorded local enrollment as SSO verification, revoke and reissue affected credentials before relying on a stricter MFA policy. The stored flag cannot reconstruct the original sign-in.

An administrator with `apitokens.AdminRevoke` can revoke a panel owner's tokens only if the administrator is also an owner or the host explicitly allows it. Set `ManagementConfig.AuthorizeOwnerRevoke` to a read-only function that returns nil for a permitted owner ID. Flint checks ordinary permissions first, then calls the function when listing actions and again in the revocation transaction. An error denies the operation. This covers single and bulk revocation. Personal settings and Laravel user tokens keep their own rules.

![Personal token issuance in React](starter-api-tokens-react.png)

![Administrator token management in Vue](starter-admin-api-tokens-vue.png)

A guest operation requires an explicit entry in `Guest`. For a public submission form enable only `Create`, supply its allowed fields and omit list and detail. An `Authorization` header always selects authentication. If the host accepts other credentials, set `HasCredentials` to detect their presence, including empty and malformed values. For example, return `len(r.Header.Values("X-API-Key")) > 0`. Check the actual value in `Authenticate` and reject ambiguous sources. Failed authentication cannot fall back to guest access. When Laravel has already identified a user, the verified principal must match that user in both namespace and ID. If configured, `Authorize` also runs for guests. Enforce request limits in the host.

### Try a personal token in Starter

Keep `FLINT_DEMO_API_TOKENS=true` and `FLINT_DEMO_CATALOG=true`. The paths below assume the default panel prefix.

1. Open **Settings → Personal settings → API tokens** at `/admin/settings/api-tokens`. Create a token with **Read catalog** (`catalog:read`), confirm and copy it once.
2. Send `GET /api/catalog/sellers` with `Authorization: Bearer <token>`. Expect 200. An independent administrator token cannot open the host's `/api/me`.
3. In project settings, open **Administrator API tokens** (`/admin/settings/admin-api-tokens`) and revoke the token. Repeat the catalog request and expect 401.

**User API tokens** (`/admin/settings/user-api-tokens`) lists host user tokens. **Prune expired** removes expired entries. Only the personal page issues your own token. With `FLINT_INDEPENDENT_AUTH=false`, sign in as a host administrator, issue a Laravel Go personal token with the same scope and revoke it in **User API tokens**. See the [Starter example](../examples/starter/README.md#demo-api-and-personal-access-tokens).

## Service keys for integrations

Use a service client when an integration needs its own credentials independently of a staff or site account. A client can have several named keys. Each key keeps its ID when its secret changes.

Flint uses [github.com/assurrussa/api v0.2.0](https://github.com/assurrussa/api/blob/v0.2.0/README.md) for client management, issuance, verification and operation receipts. The upstream PostgreSQL adapter has its own pool and migrations. Flint's `api/keystore` uses the primary Laravel Go connection in the supplied context and its own tables for SQLite, PostgreSQL or MySQL. Existing upstream tables require a separate migration plan. You can use this store directly with the upstream manager. The optional `api/servicekeys` package adds Resource API authentication, rotation policies and a settings module.

Import `github.com/assurrussa/api` as `keys`, plus `github.com/gratiflow/flint-go/api/keystore` and `github.com/gratiflow/flint-go/api/servicekeys`. Add this before `api.New` in the first example. Extend the model's row policy for the `inventory` audience and the permitted client IDs.

```go
store, err := keystore.New(keystore.Config{})
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, store.Migration())
svc, err := servicekeys.New(store, servicekeys.Config{
    Keys: keys.Config{
        Scopes: []string{"catalog:read"},
        DefaultTTL: 24 * time.Hour, MaxTTL: 90 * 24 * time.Hour,
    },
})
if err != nil {
    return err
}
publications = append(publications, api.Publication{
    Name: "inventory", Resource: "products", Path: "/inventory/products",
    List: []string{"id", "name"}, Authenticate: svc.Authenticate,
    Authorize: func(ctx context.Context, op api.Operation) error {
        caller, ok := api.Current(ctx)
        if ok && op == api.List && slices.Contains(caller.Scopes, "catalog:read") {
            return nil
        }
        return resource.ErrForbidden
    },
})
```

Run the host migrations before accepting requests. Share the same installation prefix (default `flint_`), database and scope catalog across processes. After draining requests and jobs, call `svc.Close()`. The service starts no scheduler. A replacement `servicekeys.Store` must commit the receipt, key change and rotation policy together.

Send one `Authorization: Bearer` header. Each request checks the primary database. The effective scopes are the intersection of the key, the client and the current Go catalog. The principal namespace is `flint-service` and the subject is the client ID. For a managed publication, explicitly call `manager.Enroll(ctx, "inventory", servicekeys.Identity(cred))` as an authorized operator with a trusted credential from `svc.Manager().Credential`. Rotation preserves this grant. Issuing a key alone grants no access to a managed publication.

### Manage keys with or without the panel

In a trusted host command, use `svc.Manager().CreateClient`, then `svc.Manager().IssueOnce(ctx, operationID, request)` with a `keys.IssueRequest` containing the client ID, name and scopes. Save the returned `Issued.Token` directly in the integration's secret store when `Issued != nil`. Keep it out of logs, queue payloads and notifications.

For a panel with settings, append the module to the existing modules. The same module works with independent login and host staff authentication.

```go
modules = append(modules, svc.Module(authorizeServiceKeys))
panel := flint.New(panelConfig, modules...)
options.Packages = append(options.Packages, panel)
```

Supply `authorizeServiceKeys(context.Context, servicekeys.Permission) error` to check the current operator. Require `servicekeys.View` to read and both `View` and `Manage` to make changes. Deny unauthorized operators with `resource.ErrForbidden`. Deploy React or Vue assets containing `Flint/Settings/ServiceKeys`. The screen requires `MaxTTL` of at least one day.

1. Open **Settings → Project settings → Service keys** and select **Create client**.
2. Choose the client's scopes, then select **Issue key**. Set a name, scopes and lifetime in whole days. Copy the secret from the page before selecting **Close** or leaving the page.
3. Use **Rotate key** to replace a secret. Switch the integration before confirming a pending rotation. Disabling a client suspends access and discards pending versions. Enabling it restores only valid, unrevoked keys. Revoking a key permanently disables all its versions.

![The Warehouse key awaits confirmation in the React test application](service-keys-react.png)

Omit `svc.Module` to remove the panel routes while keeping the API, host commands and stored credentials.

## Rotate service keys and recover interrupted operations

Call `svc.Rotate(ctx, job)` with a `servicekeys.Job` containing a stable `OperationID`, `CredentialID` and current `Generation`. The default plan waits up to 24 hours for the operator or trusted host to confirm, then retires the old version immediately on confirmation. A missing confirmation rolls back the pending version. Set `Plan: rotationPlan` in `servicekeys.Config` to override this per integration, using `cred.ClientID` to select the policy.

```go
func rotationPlan(_ context.Context, cred keys.Credential) (servicekeys.Plan, error) {
    return servicekeys.Plan{
        Policy: keystore.Policy{
            Strategy: keystore.OnConfirmation, Confirmation: keystore.FirstSuccess,
            Timeout: time.Hour, Fallback: keystore.Grace, Extension: 15 * time.Minute,
        },
        Overlap: 10 * time.Minute,
    }, nil
}
```

| Choice | Effect |
| --- | --- |
| `OnConfirmation` or `OnIssue` | The previous version's overlap starts at confirmation or issuance. With `OnIssue`, `Overlap` must cover `Timeout + Extension`. No overlap extends a version past its original expiry. |
| `Operator`, `Host` or `Explicit` | Accept an operator in the panel, an authenticated host calling `svc.Confirm(ctx, operationID, versionID)`, or either source. The host authenticates its own callback. |
| `Immediate` | Explicitly switch at issuance without waiting. Select `OnIssue` and zero timeout. The old key retires when the overlap ends, even if delivery fails. Upstream calls without `WithRotation` retain this behavior. |
| `FirstSuccess` | Confirm after an authorized Resource API operation returns a successful 2xx response using the new version. Use a buffered JSON response or the built-in 204. Verification alone, file and stream responses, custom responses with a nil body, or oversized cookies leave the rotation pending. |
| `Rollback`, `Grace` or `Custom` | Roll back at timeout, extend the confirmation window, or reserve the extension for a host `Decide` callback. Both extensions require a positive duration. The unconfirmed key stops working at the hard deadline or an earlier expiry, even without a worker. |

An empty `Plan` uses the 24-hour confirmation default. Set a positive `Timeout` for any other plan that expects confirmation. The standard SQLite driver starts immediate transactions. Keep that guarantee if replacing the driver.

The host can schedule `svc.Tick(ctx)` to run `Sweep` and process jobs from `Schedule`. Providing `Schedule` requires `Deliver`. For a single queued job use `svc.Dispatch`. Delivery and confirmation are separate. `Notify` is a best-effort callback for event metadata after commit. Configure durable audit logging and request throttling in the host. Successful key issuance, rotation and receipt responses include `Cache-Control: private, no-store` and `Referrer-Policy: no-referrer`. The new secret stays on the page until you close it or leave the page. Escape and clicks outside the key do not dismiss it. Check the stored operation and rotation state after interruptions.

Call `Dispatch`, `Tick` and `Sweep` outside a surrounding transaction. They return `keys.ErrConflict` inside one. Manual rotation and confirmation defer notifications to the outer commit. Delivery and decision callbacks must respect context cancellation. Treat notifications as best effort and deduplicate by operation, event kind and state.

For `FirstSuccess`, keep the API package's response observer outside any middleware that can replace the response. Append such middleware to the Laravel stack. If you prepend global middleware, call `api.ObserveResponses(m)` last in the host middleware configuration. Change the existing response in place. A replacement object, even another 2xx, leaves rotation pending. The signal means the application produced a successful response. It cannot prove network delivery or a fleet-wide rollout. Prefer explicit confirmation for clients with multiple instances.

- **Lost response.** Retry `svc.Rotate(ctx, job)` with the same ID, generation and effective rotation policy. Omitting the low-level policy requests immediate rotation and conflicts with a pending plan. To inspect a rotation receipt, load `r, err := store.Rotation(ctx, operationID)`. On success call `svc.Manager().Operation(keystore.WithRotation(ctx, r.Policy), operationID)`. A missing receipt can mean the operation is still in flight. A replay returns only the receipt. If the secret is lost, revoke the unusable key or cancel a pending rotation before issuing a replacement.
- **Delivery failure.** `servicekeys.ErrDelivery` leaves delivery uncertain. Check `store.Rotation(ctx, operationID)` and the integration. A trusted host can discard a pending version with `store.Resolve(ctx, operationID, versionID, keystore.Cancel)`. A retry cannot redeliver the secret.
- **Expired rotation.** Run `svc.Sweep(ctx)` or use **Roll back expired rotation** after the hard deadline. Only one pending rotation is allowed per key. Reload its generation before starting another rotation. Rollback never decreases it.

## Delegated access with OAuth

Use `github.com/gratiflow/flint-go/api/delegation` when the user authorizes a client to act on their behalf. The resource still sees the user's principal. The application has a separate ID and only the scopes shared by the grant, registered client and current user. Recheck the requested operation in `Authorize`. Access to the REST API never grants panel admission.

### Offer consent in the host

The optional server supports pre-registered public clients with authorization code and [PKCE S256](https://www.rfc-editor.org/rfc/rfc7636.html). There is no dynamic registration, implicit grant or refresh token. Add this to the example above before `api.New`. Adapt the model's row policy for the new publication.

```go
cfg := delegation.Config{
    Issuer: "https://login.example.org", Audience: "catalog",
    Clients: []delegation.Client{{
        ID: "reader", Name: "Reader", Scopes: []string{"catalog:read"},
        RedirectURIs: []string{"https://reader.example.org/callback"},
    }},
    Rights: currentRights,
}
ledger, err := delegation.NewStore("")
if err != nil {
    return err
}
issuer, err := delegation.NewServer(cfg, ledger)
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, ledger.Migration())
options.Packages = append(options.Packages, issuer.Routes(delegation.Authorization{
    Owner: signedInOwner, Render: renderConsent,
}))
publications = append(publications, api.Publication{
    Name: "delegated", Resource: "products", Path: "/reader/products",
    List: []string{"id", "name"}, Authenticate: issuer.Authenticate,
    Authorize: func(ctx context.Context, op api.Operation) error {
        id, ok := api.Current(ctx)
        if ok && op == api.List && delegation.ClientID(ctx) == "reader" &&
            slices.Contains(id.Scopes, "catalog:read") {
            return nil
        }
        return resource.ErrForbidden
    },
})
```

Use the same issuer, audience, registrations and primary database in each process. Run the migration on the host. An API-only process needs just `issuer.Authenticate` on its publication. Omit `issuer.Routes` there. Keep the server behind HTTPS, rate-limit its endpoints, redact credentials and callback queries from logs and follow the [OAuth security recommendations](https://www.rfc-editor.org/rfc/rfc9700.html).

- `signedInOwner(*web.Request) (flint.Principal, error)` reads the authenticated browser session. Return `api.ErrUnauthenticated` to invoke an optional `Login` handler on GET. For independent accounts use a host-verified identity in the matching namespace. Keep independent session cookies scoped to their existing path. Choose `Authorization.Prefix` within the protected area if needed.
- `currentRights(context.Context, flint.Principal) (delegation.Rights, error)` reads the active account and its delegable scopes on every use. Return `delegation.ErrInvalidGrant` for a disabled account. Change the durable `Epoch` when disabling or replacing it so restored access needs fresh consent. Return storage errors to deny access during an outage.
- `renderConsent(*web.Request, delegation.Prompt) *web.Response` shows the client, audience, scopes and explicit allow and deny controls. With no renderer the response is JSON. Keep the prompt private. For managed publications use `OnConsent` to call `manager.Enroll` with an authorized operator context and `delegation.Identity(grant)` before releasing the code. Enrollment failure consumes the prompt. Never turn a consenting user into a manager.

| Endpoint | Host and client responsibilities |
| --- | --- |
| `GET /oauth/authorize` | Send `response_type=code`, `client_id`, exact `redirect_uri`, space-separated `scope`, fresh unpredictable `state` (8–1000 visible ASCII characters), `code_challenge` and `code_challenge_method=S256`. Register HTTPS callbacks or an exact HTTP loopback IP for a native client. |
| `POST /oauth/authorize` | Use the web CSRF stack. Submit a form with `requestId`, `allow=true` or `allow=false` and `_token`, or JSON with a boolean and CSRF header. The browser follows a 303 to the registered callback. Verify `state` and `iss` before accepting a code or handling `access_denied`. |
| `POST /oauth/token` | Send a form with `grant_type=authorization_code`, `client_id`, `redirect_uri`, `code` and `code_verifier`. Use `oauth2.AuthStyleInParams` in Go. The response contains a bearer token. The first exchange must precede code expiry. A verified replay revokes the associated active token even after code expiry. Other grants remain valid. |
| `GET /oauth/connections` | List active connections to registered clients for the signed-in owner, with their currently available scopes and expiry. |
| `POST /oauth/revoke` | Send `{"clientId":"reader"}` with CSRF. The next request from this app is denied. Pending prompts and codes for it are canceled too. Other owners and clients keep their connections. |

The prompt, code and access token last five minutes, one minute and one hour by default. Configure `ConsentTTL`, `CodeTTL` (at most ten minutes) and `TokenTTL`. Run `ledger.Prune(ctx, now, limit)` in batches of 1–1000. Keep token exchange outside host transactions so a rejected replay can commit revocation. Use a new client ID after a transfer of ownership. See the [consent tests](../api/delegation/flow_test.go) and [standalone API test](../api/delegation/process_test.go).

If confirmation or enrollment fails, Flint closes the code. Start a new consent request. Make `OnConsent` idempotent per grant. Custom `Ledger` implementations must retain the redeemed code binding until token expiry and return the original code expiry from `Code`. Filter replaced client registrations in `Grants`. Flint allows up to five seconds to close a rejected code even after request cancellation.

Register exact callback URLs without IPv6 zone identifiers. Apply rate limits and request deadlines to the consent route in the host. The built-in store serializes prompt creation with revocation and finishes its transaction before calling `Render`. When overriding system time for an external provider, use the same clock for `IntrospectionConfig.Now` and `Config.Now`.

## External OAuth provider and token introspection

Leave login, consent, denial and selective revocation with your provider. Use the same `cfg` with the provider's issuer, audience, clients and local rights. Omit the embedded server, its routes and migration. Use `verifier.Authenticate` instead of `issuer.Authenticate`. The built-in [RFC 7662](https://www.rfc-editor.org/rfc/rfc7662.html) adapter uses HTTPS and client authentication via Basic.

```go
provider, err := delegation.NewIntrospection(delegation.IntrospectionConfig{
    Endpoint: "https://login.example.org/introspect",
    Issuer: cfg.Issuer, Audience: cfg.Audience,
    ClientID: resourceServerID, ClientSecret: resourceServerSecret,
    Resolve: resolveAccount,
})
if err != nil {
    return err
}
verifier, err := delegation.NewVerifier(cfg, provider)
if err != nil {
    return err
}
```

Require active access tokens with `token_type=Bearer`, `iss`, `sub`, `client_id`, `aud`, `scope` and `exp`. The introspection endpoint must reject other token kinds. In `resolveAccount(context.Context, delegation.IntrospectionClaims) (delegation.IntrospectionIdentity, error)` bind the issuer and subject to a local owner. Supply its epoch **at grant time** and a stable unique credential ID, which defaults to `jti`. Map unknown grants to `delegation.ErrInvalidGrant`. For a different provider contract pass a custom `delegation.Provider` to `delegation.NewVerifier`. Each request checks the provider and current rights. An outage blocks access. See the [isolated provider test](../api/delegation/external_test.go).

To disable delegation remove these authenticators, publications and issuer routes. Retain the ledger. Revoke unwanted connections before re-enabling. Personal tokens and service keys work independently.

## Relations, actions and custom operations

Use `api.Publication.Endpoints` to expose specific operations independently of CRUD. For example, register an order model with a revision, an `approve` action that writes `status` and allows bulk use, and an editable `items` relation manager pointing at a second registered model. Supply the publication to `api.New` and check each operation in `Authorize`. Use `approve.Operation()` for the exact permission `action.approve`. The same name is used by `Guest`, the live settings, grants and caches. Grant `bulk-action.approve` separately.

```go
approve := api.Endpoint{Kind: api.Action, Key: "approve", Fields: []string{"status"}}
orders := api.Publication{
    Name: "orders", Resource: "orders", Path: "/orders", PageSize: 20,
    Authenticate: verifyOrderClient,
    Authorize: authorizeOrderOperation,
    Endpoints: []api.Endpoint{
        approve,
        {Kind: api.BulkAction, Key: "approve", Fields: []string{"status"}},
        {Kind: api.RelationList, Key: "items", Fields: []string{"id", "quantity"}},
        {Kind: api.RelationUpdate, Key: "items", Fields: []string{"quantity"}},
        {Kind: api.CustomRead, Key: "summary", Fields: []string{"name"},
            Handle: func(_ context.Context, row api.Record) (map[string]any, error) {
                return row.Values, nil
            }},
    },
}
```

The paths below use the default Laravel API prefix. Each route requires its own declaration. Set `Key` only for a named manager, action or custom operation. A key is part of the permission, so use a new one when its meaning changes. For mutations send JSON, with a revision as a string or a quoted `If-Match` for a single record. Reload the affected record on 409.

| Declaration and request | Contract |
| --- | --- |
| `RelationList` · `GET /api/orders/7/-/relation-list.items` | Accepts `page`, `pageSize` and `fields`. Returns only visible linked rows. For a versioned target, `revisions` aligns with `items`. |
| `RelationCreate` · `POST /api/orders/7/-/relation-create.items` | Send `{"values":{"quantity":3}}`. The manager supplies the parent key. |
| `RelationUpdate` · `PATCH /api/orders/7/-/relation-update.items/82` | Send `{"revision":"4","values":{"quantity":5}}`. The revision belongs to the child. Both resource policies apply. |
| `RelationAttach` and `RelationDetach` · `POST /api/orders/7/-/relation-attach.tags/9` or `relation-detach.tags/9` | For an explicitly allowed many-to-many pair send `{"revision":"2","childRevision":"1"}`. The link has its own lifecycle. Neither model is deleted. |
| `Action` · `POST /api/orders/7/-/action.approve` | Send `{"revision":"2","confirmed":true}`. Supply `values` for an action form. Declare all registered output fields. A single effect-only action takes no output fields. The response contains a count and record references. |
| `CustomRead` · `GET /api/orders/7/-/custom-read.summary` | The host receives a projected record and may return a subset of its visible keys. |
| `CustomUpdate` · `PATCH /api/orders/7/-/custom-update.normalize` | Supply a revision and optional `values`. The handler receives the locked projection and proposed `Input`. Return a nonempty patch of visible, writable fields. The model validates and saves it. |

Choose the built-in action executor for registered actions. To implement a different command, supply a `Handle` function on `CustomRead` or `CustomUpdate`. Handlers run after admission and row checks. Treat them as trusted code. Keep them retry-safe, avoid external side effects inside the transaction and never put sensitive data under an allowed key. See the [HTTP command tests](../api/commands_test.go) and [relation tests](../api/relations_test.go).

## Bulk operations and trash

An explicit REST selection for trash, restore or permanent deletion also works when the panel uses `datagrid.LoadMore`. The panel itself still has no bulk selection in this mode.

Each endpoint can work without a list page. `PageSize` limits one page or selection and defaults to 25. Use distinct, revisioned IDs. Mutations check every target and roll back the whole database change on failure. The host remains responsible for external effects. Use `POST` with this payload for `/api/orders/-/bulk-action.approve`, `bulk-delete`, `bulk-restore` or `bulk-force-delete`. For `BulkAction`, the registered action must allow bulk writes. Effect-only actions cannot run as a batch.

```json
{"confirmed":true,"records":[{"id":"7","revision":"2"},{"id":"9","revision":"4"}]}
```

For `BulkUpdate` send the same selection and a common `values` patch to `POST /api/orders/-/bulk-update`. Declare only the fields this endpoint may edit. Each write uses the resource's validation and lifecycle. `BulkDelete` deletes ordinary records and uses the resource's bulk trash policy for soft-deleted models.

- `Trash` reads deleted records at `GET /api/orders/-/trash` with an explicit field list. It uses normal row and field policies. Versioned records include a parallel `revisions` array.
- `Restore` accepts `POST /api/orders/7/-/restore` with `{"revision":"3"}`.
- `ForceDelete` requires an independent permanent deletion policy and `DELETE /api/orders/7/-/force-delete` with `If-Match: "3"`. Enable the matching model flags for each bulk trash operation. See the [trash lifecycle tests](../api/trash_test.go).

## History, comparison and restoration

History returns at most 20 entries per request. A smaller `PageSize` from the publication, live settings or credential also applies. The external source must respect `Query.Limit`. Returning extra entries fails the request because truncating an opaque page would skip entries.

Configure history on the model and pass the host journal in `api.Config.Journal` for built-in history. Supply it in each writer process. For external history, configure the model's source. Comparing or restoring an external version requires a version finder. Select fields independently for each endpoint. Masked fields cannot be declared. The API also applies current record and field permissions.

| Endpoint | Request |
| --- | --- |
| `History` | `GET /api/orders/7/-/history` returns entries, projected changes and a continuation cursor when available. Pass it as `cursor`. |
| `Compare` | `GET /api/orders/7/-/compare?from=11&to=12` compares two visible versions by entry ID. Treat IDs as opaque strings. |
| `RestoreVersion` | `POST /api/orders/7/-/restore-version` with `{"version":"11","revision":"4","fields":["name"]}` restores only explicitly selected fields. Both history and current write policies apply. |

For managed endpoints, select `operation:field` pairs in **Allowed operations**, or the operation name alone for a fieldless command. Removing the last field blocks access. Registering a new endpoint does not add it to existing managed grants. See [journal and external history tests](../api/history_test.go) and [managed endpoint settings](../api/settings/README.md).

## Record files

Enable each operation separately for an optional `manual` field declared with `fields.File` or `fields.FileFromProfile`. Pass any [shared upload profiles](./files-and-richtext.md#shared-upload-profiles) in `api.Config.UploadProfiles`.

```go
publication.Endpoints = append(publication.Endpoints,
    api.Endpoint{Kind: api.FileDownload, Fields: []string{"manual"}},
    api.Endpoint{Kind: api.FileUpload, Fields: []string{"manual"}},
    api.Endpoint{Kind: api.FileDelete, Fields: []string{"manual"}},
)
```

| Request | Behavior |
| --- | --- |
| `GET /api/products/42/-/file-download?field=manual` | Streams the current attachment with `Cache-Control: private, no-store`. Bypasses `Respond`. |
| `POST /api/products/42/-/file-upload?field=manual` | Send one `multipart/form-data` part named `file`. The multipart profile limits size and detected MIME type. |
| `DELETE /api/products/42/-/file-delete?field=manual` | Send an empty body to detach an optional file. Further downloads return 404. |

For downloads and uploads configure a private Laravel disk. Local disks must be private, S3 and Cloud disks must omit the public URL, and both disks behind a read-through disk must be private. The host enforces bucket permissions.

Both writes require a revision column and a quoted `If-Match` value such as `"3"`. They return the record ID and new revision. Reload on 409. Each request checks the publication, row and field. The server selects the disk and object key. Database rollback preserves the old reference. The host manages retention and cleanup of stored objects, including replaced, detached and uncommitted uploads. See the [HTTP API tests](../api/files_test.go).

## Import and export CSV or XLSX

Enable either direction independently. On the resource, configure `operations.Import[T]()` or `operations.Export[T]()` with the permitted fields, formats, policy and row and byte limits. For example, publish the following endpoints for a partner whose resource accepts `sku` and `stock` and matches by SKU. Authorize each operation separately in the publication.

```go
publications[1].Endpoints = append(publications[1].Endpoints,
    api.Endpoint{Kind: api.ImportPreview, Fields: []string{"sku", "stock"}},
    api.Endpoint{Kind: api.ImportApply, Fields: []string{"sku", "stock"}},
    api.Endpoint{Kind: api.Export, Fields: []string{"sku", "stock"}},
)
```

Preview alone issues no confirmation. To enable writes, publish both import endpoints with the same field set. Include every match key and required input. Enable `AllowApply()` and the intended create or update operations on the importer. Use a unique database constraint for the match key within its scope, revisions, resource history and `api.Config.Journal`. All inputs compared with an existing row must be readable, even if the submitted value is unchanged. Keep the application's signing key stable across instances.

Run the journal migrations and `operations.ImportMigrations(prefix)` on the model's writer, including the default connection. Use `operations.ImportMigrations("")` for standalone access with the default `flint_` prefix. If you set `BindAccess: panel.BindResourceAccess`, pass the panel's effective `TablePrefix`, for example `operations.ImportMigrations("desk_")`. Guest requests skip `BindAccess`. If the same API accepts both guests and authenticated users with a custom panel prefix, install both sets of import migrations. See the [panel prefix test](../e2etest/resource_api_transfer_sql_integration_test.go).

Use `Import.Unique` for batched `WHERE IN` lookups. Only matching records, including matches in the trash, need list and field access. A denial for a hidden match may reveal that a value exists. For sensitive fields, deny comparisons up front in the host. `UniqueScope` adds conditions. `UniqueResolver` supplies candidate IDs. Both work in the panel and standalone API. See [import performance](actions-and-data.md#import-performance).

Declare `UniqueScope` and `UniqueResolver` together with `Unique` in any order. An invalid ID from a host resolver returns 500. Malformed requests still return 400. The target column determines equality for stored matches and duplicates within the file.

1. POST `multipart/form-data` to `/api/partner/products/-/import-preview` with one `file`, `format` (`csv` or `xlsx`) and optional `mapping` such as `{"sku":1,"stock":2}`. Column numbers start at one. Omitting the mapping enables header matching. The response includes the effective mapping and counts. `ready` describes the mapping. Only a clean, complete preview can return `confirmation`.
2. POST the same file, format, mapping and `confirmation` to `/-/import-apply` under the same publication. The first write must start within 15 minutes. On a lost response repeat that request to retrieve the committed counts for up to 24 hours. A changed plan requires another preview. Retries recheck access.
3. POST `{"format":"xlsx","fields":["sku","stock"]}` as JSON to `/-/export` under that publication. Omit `fields` for all permitted export columns. The file covers the scoped collection independently of pagination. Keep row policies free of database queries while the export cursor is open. The generated download bypasses `Respond` and the buffered-response hook `AfterSuccess`.

Imports require a verified `Identity.CredentialID` or, for an explicitly enabled guest, a trusted `Publication.GuestID` callback. Confirmations bind the source, mapping, database, publication, resource and caller, including the application and credential. The API omits cell values and validation messages from import responses. See the [HTTP tests](../api/transfer_test.go).

## Background operations

Use a named job for work on a revisioned record. The host supplies the computation and the identity resolver. Synchronous routes work without `api.Jobs`, a queue, a worker or any job tables. This example uses an existing order publication and `laravel.Options`. Import [api/jobstore](../api/jobstore/README.md) for the optional Laravel Go SQL adapter.

The example uses `errors`, `time`, `math/rand/v2` as `rand` and `github.com/gratiflow/flint-go/access`. The host implements `summaries.CreateOrGet`. Give the summary table a unique `job_id`. In one transaction insert the summary under `row.JobID` or return the saved value if that key already exists. If a worker stops after committing the summary, the next delivery returns the same result.

```go
store, err := jobstore.New("order_jobs")
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, store.Migration())
cfg.Jobs = &api.Jobs{
    Store: store, Version: "orders-v1",
    Restore: restoreOwner,
    Queue: "orders",
    Retry: api.JobRetry{Tries: 1},
    Queues: map[string]api.JobRetry{
        "summaries": {
            Tries: 3, Backoff: []time.Duration{4 * time.Second, 8 * time.Second},
            ShouldRetry: func(_ context.Context, _ int64, err error) bool {
                return errors.Is(err, access.ErrUnavailable)
            },
            RetryJitter: func(_ int64, backoff time.Duration) time.Duration {
                return rand.N(backoff/4 + 1)
            },
        },
    },
}
publication.Endpoints = append(publication.Endpoints,
    api.Endpoint{
        Kind: api.JobStart, Key: "summary", Queue: "summaries", Fields: []string{"name"},
        Handle: func(ctx context.Context, row api.Record) (map[string]any, error) {
            name, err := summaries.CreateOrGet(ctx, row.JobID, row.Values["name"])
            if err != nil {
                return nil, err
            }
            return map[string]any{"name": name}, nil
        },
    },
    api.Endpoint{Kind: api.JobStatus, Key: "summary"},
    api.Endpoint{Kind: api.JobResult, Key: "summary", Fields: []string{"name"}},
)
cfg.Publications = append(cfg.Publications, publication)
server, err := api.New(cfg)
if err != nil {
    return err
}
options.Packages = append(options.Packages, server)
```

Implement `restoreOwner(ctx context.Context, owner api.JobOwner) (api.Identity, error)` using the host's current credential and account directory. Verify the credential ID, expiry, revocation, subject, application and current scopes. A stored ID alone never proves access. An installation that only stores token hashes needs a server-side lookup by a nonsecret reference supplied at issuance. Never enqueue a bearer token. Use `api.Current` in resource policies, including in workers, which have no HTTP session.

Declare each route and check its exact operation name in `Authorize`. Status and result routes require the matching start declaration. Rechecking the start permission prevents someone who lost it from reading old results.

For guests, list the start operation and each allowed retrieval operation in `Guest`. When polling or reading results, Flint checks the requested operation and the original start operation independently for the same visitor. Each `Decide` call can return restrictions specific to its operation.

| Request | Response |
| --- | --- |
| `POST /api/orders/7/-/job-start.summary` with `{"revision":"4"}` | HTTP 202 and a receipt with `id` and `status`. |
| `GET /api/orders/7/-/job-status.summary/{job}` | One of `queued`, `running`, `succeeded`, `failed` or `denied`. |
| `GET /api/orders/7/-/job-result.summary/{job}` | The projected `data` and revision after success. A pending or failed result returns 409. |

The callback receives visible field values and returns a nonempty subset of their keys, up to 1 MiB of JSON. Only declared result fields are returned. Never place sensitive data under a public key. Flint checks the publication, job version, record, revision, owner, application, credential and **every original input field** at execution and retrieval. A changed input invalidates the job even at the same revision. If IDs can be reused, set `Jobs.Binding` to return a stable, unique tenant and record generation for the authorized row. A new generation must have a different binding even when all fields match.

For guest jobs and imports, declare the relevant `Guest` operations and supply `Publication.GuestID` from a verified visitor session. The resolver runs on every guest route in this publication. Reject missing or untrusted sessions and publish anonymous lists separately. Use `api.Visitor(ctx)` to scope rows. For a guest job, revalidate the publication-specific digest in `owner.GuestID` and return an empty identity. Use a new `Jobs.Version` when changing identity rules or replacing a handler. Disabling the routes leaves stored data intact.

### Queues and retries

Only `JobStart` accepts `Endpoint.Queue`. It takes precedence over `Jobs.Queue`. Leave both empty to use the Laravel connection's default queue. To apply a `Jobs.Queues` override, name the queue explicitly. Each unset field inherits from `Jobs.Retry`. Use one queue name of up to 255 characters, without commas, control characters or leading or trailing whitespace.

By default Flint allows **two attempts in total**, with a 30-second delay and no jitter. It retries only temporary failures **before `Handle` starts**, while restoring access or reading and checking the record. These include `access.ErrUnavailable`, database deadlocks, lock timeouts, lost connections, `driver.ErrBadConn` and `context.DeadlineExceeded` from a dependency while the worker context is still active.

- `Tries: 1` disables these retries, as for `orders` above. Zero inherits the attempt limit. `Backoff` repeats its last delay. A `nil` slice inherits the delays and an empty slice sets the base delay to zero.
- `ShouldRetry(ctx, attempt, err)` replaces the default classification. Attempts start at one. In the example only `access.ErrUnavailable` qualifies on `summaries`. Access denials (return `resource.ErrForbidden` for a revoked credential) and record conflicts end in `denied` without calling this function. Errors from `Handle`, invalid results, nonretryable errors and exhausted retries end in `failed`.
- `RetryJitter(attempt, backoff)` is optional. Return a nonnegative **addition** to the base delay. The example adds up to 25%, so the two delays are 4–5 and 8–10 seconds. Each delay starts when the store defers the failed attempt.

### Delivery and recovery

Register the same package, migrations, application key and durable queue in both processes. Install missing database queue tables with `queue.CreateTables`. Register one built-in queue handler per application and run `queue:work` for every selected queue. Avoid `sync` and `discard` drivers.

HTTP 202 confirms that the job was saved. Poll its ID even if dispatch failed. Repeating the POST creates a new job. The native queue carries only the ID and `queue.Options`. Flint saves the queue name, attempt limit, backoff and five-minute timeout in `Job.Options` for redispatch. Older jobs without options use current defaults on redispatch. The worker supplies the current callbacks. A custom `Jobs.Dispatch(ctx, id)` receives only the ID. Its consumer calls `server.RunJob(ctx, id)` in a clean application context outside a transaction.

Schedule `server.RedispatchJobs(ctx, 100)` periodically outside transactions (batch size 1–1000). It republishes undelivered jobs, due retries and jobs with expired leases. Monitor scheduler errors and pending jobs. `RunJob` can return the original error even when a retry is scheduled. Read the stored status to distinguish `queued` from `failed`. The host controls retention. The native worker reports failures to Laravel without including the underlying error message. A host that needs the original error can observe it in its own `RunJob` consumer.

The SQL store implements `api.JobDeferrer`. It returns a deferred job to `queued` and blocks early claims and redispatch until the delay expires. Upgrade all workers and schedulers together because older versions treat every `queued` job as ready. If a custom `api.JobStore` lacks `JobDeferrer`, an attempt eligible for retry stays `running` until its six-minute lease expires. Recovery then depends on redispatch.

A stopped worker, cancellation or a failed final write can also leave a job `running` until its lease expires. Even with `Tries: 1`, the handler may run again. Use `row.JobID` as the idempotency key for external effects. See the [retry tests](../api/job_retry_test.go), [worker restart test](../api/jobs_process_test.go) and [access and recovery tests](../api/jobs_test.go).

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

`Seed` inserts missing defaults in batches and validates the stored rows in the same transaction. Rerunning it preserves operator changes. A missing or inconsistent row aborts the transaction.

For authenticated requests to a managed publication, set `Grant: manager.Grant` on `api.Config`. A trusted operator must call `manager.Enroll(ctx, name, identity)` at issuance or explicit enrollment. The verified identity includes a principal and `CredentialID`. The personal token adapters `api.LaravelToken` and `api.Bearer` derive it with `api.BearerID(raw)`. Never store the raw value. Enrollment fixes the maximum permissions for this credential. Widening live settings does not expand them. Use `manager.RevokeGrant` to end that enrollment. Guest operations still use the current public policy.

The API reads committed rules on every request. A missing managed row or unavailable store blocks the request. Stored restrictions and the caller's `Identity.Restrictions` can only narrow the Go declaration. A nil list inherits its ceiling. An empty list grants nothing. Remove the settings screen independently of the reader to retain existing restrictions. A host can replace the reader with its own `api.Config.Settings` function.

## Optional access caches

Direct checks are the default. A separate process reads the committed rules on its next request, even if a notification was lost. When delayed revocation is acceptable, configure one `github.com/gratiflow/flint-go/api/cache` instance per publication. Choose `cache.ARC`, `cache.RCU` or `cache.Custom`. Supply authoritative settings, a grant reader for managed credentials, and a rights callback that reports the oldest observation used. Assign `publication.Decide = decisions.Decide` and call `decisions.Close()` on shutdown. Keep `Authenticate` and `Authorize` on each request.

The earliest upstream observation starts the `MaxAge` window. An earlier absolute expiry still applies. A stale result cannot authorize a request if refresh fails. Invalidation can shorten the window. Work already in progress may finish.

For guests, the cache calls `Settings` and `Rights` on every request. `Rights` receives a zero `api.Identity`. Both sets of restrictions apply, including the freshness limits on rights. Guest requests skip the credential grant and never use the decision store.

See the [cache configuration example](../api/cache/README.md) for the lifetime of decisions and custom storage requirements.
