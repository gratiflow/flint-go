# Publication settings

Use `github.com/gratiflow/flint-go/api/settings` when operators need to change API access without redeploying the host. The optional **API publications** resource uses Flint's ordinary list and edit forms, with English and Russian labels. Its default panel path is `/admin/api-publications`.

## Connect the applications

Use the same `[]api.Publication` in the API and the settings manager. In this example `catalog` already declares list fields, guest access and a page size. The host supplies `authorizeManagers(ctx, operation)` to check the current operator's rights for `resource.List` and `resource.Update`. Deny unverified or revoked principals with `resource.ErrForbidden`.

```go
manager, err := settings.New(settings.Config{
    Publications: publications,
    Editable: map[string][]string{
        "catalog": {settings.Disabled, settings.Operations, settings.Guest,
            settings.List, settings.PageSize},
    },
    Authorize: authorizeManagers,
})
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, manager.Migration())
```

Run the host's Laravel migrations, then call `manager.Seed(ctx)` with a database context in a trusted setup command. Handle its error before serving requests. Seeding initializes new managed rows to the declared permissions. Repeating it preserves existing edits, including disabled publications. Each managed publication needs a unique, stable name.

Register the resource in the panel process alongside the other CRUD registrations. The host still controls panel admission.

```go
panel := flint.New(panelConfig, flint.CRUD(manager.Resource()))
options.Packages = append(options.Packages, panel)
```

The API process uses the manager's readers and the same database. Requests use the writer connection so a change takes effect after commit even with read replicas. A missing managed row or a database error blocks access.

```go
server, err := api.New(api.Config{
    Resources: registrations,
    Publications: publications,
    Settings: manager.Settings,
    Grant: manager.Grant,
})
if err != nil {
    return err
}
options.Packages = append(options.Packages, server)
```

To remove the screen while retaining restrictions, omit `manager.Resource()` from the panel and keep `manager.Settings` in the API. Publications absent from `Editable` use their Go declarations alone. A host using its own settings storage can supply a different `api.Config.Settings` callback.

The default tables are `flint_api_settings` and `flint_api_grants`. For a custom Flint table prefix, declare a type with a constant prefix and replace `settings.New(cfg)` in both processes with `settings.NewWithPrefix[office](cfg)`. Use the same prefix in the panel configuration and migrations.

```go
type office struct{}

func (office) TablePrefix() string { return "office_" }
```

## Enroll and revoke a credential

Each authenticated credential needs a grant for each managed publication. Guests and code-only publications skip this step. During issuance or explicit onboarding, use a verified owner and the identifier supplied by the verifier. Both `api.LaravelToken` and `api.Bearer` use `api.BearerID`. Keep the raw bearer value out of settings and logs.

```go
identity := api.Identity{
    Principal: verifiedOwner,
    CredentialID: api.BearerID(issuedToken),
    Restrictions: credentialLimits,
}
return manager.Enroll(operatorCtx, "catalog", identity)
```

The operator in `operatorCtx` needs both list and update rights under `Config.Authorize`. Enroll before handing out the credential. Enrollment records the intersection of the publication's current limits and `identity.Restrictions`. Supply the complete restrictions known at issuance. The host still verifies token validity and checks scopes and resource permissions on every request.

Later edits can narrow that access. Raising a limit or adding fields cannot expand an existing grant. A missing grant, an incomplete grant or a repeated enrollment fails closed. To withdraw access permanently, call `manager.RevokeGrant(operatorCtx, "catalog", identity)` with the same principal and credential ID. This keeps the revoked row. Issue a different credential for fresh access.

## Edit from Go

Use a Laravel context carrying the verified management principal. The manager checks its own `Authorize` callback on every edit. A stale revision returns a `*resource.ConflictError`. Read the current form and resolve the conflict before submitting another change.

```go
current, err := manager.ReadForUpdate(ctx, "catalog")
if err != nil {
    return err
}
_, err = manager.Update(ctx, "catalog", resource.UpdateCommand{
    Revision: current.Revision,
    Values: map[string]any{
        settings.List: []string{"name"},
        settings.Guest: []string{},
        settings.PageSize: 5,
    },
})
return err
```

| Editable keys | Go value |
| --- | --- |
| `Disabled` | `bool` |
| `Operations` | `[]string` of CRUD operation names and endpoint choices described below |
| `Guest` | `[]string` of declared guest operation names |
| `List`, `Detail`, `Create`, `Update` | `[]string` of fields for that operation |
| `Filters`, `Sorts` | `[]string` of published query keys |
| `PageSize` | Positive integer up to the publication limit for pages and bulk selections (default 25) |

The standard multi-select shows the combined choices for each editable setting. Each save checks the selected publication's own declaration. Routes, identity providers and resource policies remain in Go. The API intersects the saved selection with the current code, caller restrictions and resource policies on each request. Clearing the last field disables its operation. Removing a field during an upgrade cannot expose another one in its place.

### Select endpoint fields

For `Publication.Endpoints`, use the same `Operations` setting in Go and the panel. Select each allowed field as `operation:field`. An endpoint with no fields uses just its operation name. The following selection enables one field on each of two custom reads and permits restore.

```go
values := map[string]any{
    settings.Operations: []string{"custom-read.price:name", "custom-read.stock:id", "restore"},
    settings.Guest:      []string{"custom-read.price"},
}
```

Submit the full selection on each edit, including any CRUD operations you want to keep. Guest access also requires the operation to be enabled and declared in `Publication.Guest`. The panel combines up to 250 distinct choices per multi-select across editable publications.

An existing row never inherits newly declared endpoint choices when you rerun `Seed`. Changing an action from fieldless to writing fields, or the reverse, requires a new selection. For a fieldless endpoint the manager records `Endpoint.AccessFields()` in grants so an empty or missing field set still denies access. A paged operation also requires a positive grant limit even if the publication omits the ordinary list.
