# Upgrading a host application

These steps target Flint `v1.0.0-rc.6` (pre-release candidate on Go 1.27.5 and
Laravel Go `v0.7.0`). Record your running versions and take a verified database
backup before modifying dependencies.

> **Version alignment**
> Keep `go.laravel.com`, `flint-go`, `flint-go-assets`, optional `integrations/*`
> adapters, and custom npm SDK builds on the same release line. APIs
> introduced in RC.2 (presets `BaseModules`/`FullModules`, `PasswordHasher`,
> `WithEmbeddedBackground`, `monitor.Health`, `TypedSettingsPage`, `MoneyMinor`,
> `ScaledInt`, `useTusUpload`, `MediaPreview`) require `v1.0.0-rc.2+`.
> Back up the database and verify `flint:doctor --strict --json` before opening
> traffic.

## Version compatibility matrix

| Channel | `flint-go` | `flint-go-assets` | React/Vue SDKs and components | `integrations/*` | `go.laravel.com` |
| --- | --- | --- | --- | --- | --- |
| RC.1 | `v1.0.0-rc.1` | `v1.0.0-rc.1` | `1.0.0-rc.1` | `v0.1.0-rc.1` | `v0.5.0` |
| RC.2 | `v1.0.0-rc.2` | `v1.0.0-rc.2` | `1.0.0-rc.2` | `v0.1.0-rc.2` | `v0.7.0` |
| RC.3 | `v1.0.0-rc.3` | `v1.0.0-rc.3` | `1.0.0-rc.3` | `v0.1.0-rc.3` | `v0.7.0` |
| Previous RC.4 | `v1.0.0-rc.4` | `v1.0.0-rc.4` | `1.0.0-rc.4` | `v0.1.0-rc.4` | `v0.7.0` |
| Current RC.5 | `v1.0.0-rc.5` | `v1.0.0-rc.5` | `1.0.0-rc.5` | `v0.1.0-rc.5` | `v0.7.0` |
| Candidate RC.6 | `v1.0.0-rc.6` | `v1.0.0-rc.6` | `1.0.0-rc.6` | `v0.1.0-rc.6` | `v0.7.0` |

## Upgrading from RC.5

The RC.6 commands below target the proposed versions. Use the candidate
archives for a private rehearsal. Registry installs require published tags.
Keep Go 1.27.5, Laravel Go `v0.7.0` and contract `9`.

1. Save your deployed binary, workers, module graph, npm lockfile, complete
   assets and database backup together. Use named Go fields in extended
   structs. Update only the adapters you use. Pin the optional speech package
   and both SDK component packages you use to `1.0.0-rc.6`.
2. Existing panels need no blanket schema conversion. Run registered
   migrations for newly enabled modules. For [AuthHub](admin-auth.md),
   check both qualified migration ledgers before retiring any workaround.
   Keep the existing connection and schema unless moving to a separate store
   deliberately. A named connection has a distinct migration and cookie.
   Investigate ambiguous historical rows before changing them.
3. Rebuild custom clients. Check `externalOperations` for external job sources,
   `independentApiTokens` for independent tokens and the registered security
   page when enabling account settings. Review saved role grants and
   source policies. Preserve host checks on each fetch and retry.
4. Run the [upgrade checks](cli.md#check-an-upgrade) against the release
   receipt. Exercise both sessions, refused and permitted requests, a lost
   response and a fresh sign-in before enabling traffic.

## Upgrading from RC.4

RC.5 keeps Go 1.27.5, Laravel Go `v0.7.0` and client contract `9`. It adds
no database migrations. Use the matching prebuilt assets or rebuild your
custom client with SDK `1.0.0-rc.5`. Deploy the complete client build with
the updated server. When the client refreshes the operation list, the server
uses the new `X-Flint-Operation-Scope` header to detect a change of owner
or partition.

- Switch positional Go struct literals to named fields for types that gained
  fields, including `flint.ActionEffect`.
- Check `flint-manifest.json` before enabling new features.
  [Single-record actions](actions-and-data.md#prefill-a-record-action-and-update-dependent-choices)
  with `ResolveForm` require `actionFormState`. Register any custom editors
  used in action forms. [Widget pages](custom-pages.md#build-an-order-desk-in-go)
  require `Flint/Widgets`.
- Review overlapping translations. A field or component label takes priority
  over `LocaleOptions.Messages` even when the label uses a base language
  and the panel uses a regional tag. Panel messages take priority over Laravel.
- With independent login, `panelRequest` and `usePanelRequest` omit cookies
  and panel tokens for unlisted URLs inside the panel. Connect
  [application routes](routing.md#connect-application-routes-to-panelfetch)
  with `panel.FetchRoutes()`. Add `flint.WithSiteSession()` only where
  the endpoint needs the site's session.
- Check [custom TUS endpoints](sdk.md#attach-a-resumable-upload-to-a-draft).
  HEAD must return `Upload-Length` and `Upload-Offset`. A successful PATCH
  must return HTTP 204 and the exact new `Upload-Offset`. If you omit
  `chunkSize`, `useTusUpload` uses the transport default.

## Upgrading from RC.3

Existing `Run` actions keep working. No new database migrations are required.
To enable [record selection and confirmation plans](actions-and-data.md#select-records-and-calculate-the-effect-of-a-command),
install the RC.5 prebuilt clients or rebuild your custom client with SDK
`1.0.0-rc.5` and the `collectionActionPlans` capability.

With `Selection`, declare `SelectionSource` if you replace the list handler
or combine `ListScope` with `AllAccessibleRows`. Use `flint.ResourceSelection()`
only when the standard resource rules match your needs. In `AllAccessibleRows`
mode the standard source ignores both `DefaultFilters` and `ListScope`. Keep
mandatory restrictions in `Scope` and access policies.

When using `Plan`, check `PlanVersion` in the same transaction as the write
in `Apply`. Enable `Idempotent` only if your application deduplicates requests
by ID.

## Upgrading from RC.2

Laravel Go stays at `v0.7.0`. Update the prebuilt clients or rebuild your
custom client with SDK `1.0.0-rc.5` before using [custom CRUD routes](routing.md).
Existing resources keep their default routes and action permissions unless
you override them.

If you use [embedded workers](background-operations.md), the first recovery
pass now starts immediately. When your app needs a database lock or a
running service first, declare that dependency with `Module.Requires`
and acquire it in `ServerRuntime`.

## Optional Resource API modules

Starting with RC.2, you can opt into the [Resource API](resource-api.md).
Updating a host alone installs no publications or OAuth endpoints. Keep the
Laravel Go session model, token middleware and personal token table in place.
Apply migrations only for the modules you register. Configure identical
issuer and client identities across processes before enabling delegation.
Keep the previous code and database backup available for rollback. Remove
routes first and preserve the revocation ledger when rolling back.

For existing REST writers, check that the resource permits list access to
the target row and send its canonical ID. A list route is optional. The API
rechecks visibility under the write lock, including after earlier batch hooks.
Declare additional routes with `Publication.Endpoints`. Select their permissions
in managed publications and enroll a new credential if a caller needs more
access. Existing grants keep their ceilings. External history sources must
respect `Query.Limit` and return the requested version ID from `Find`.

If you used an earlier development build, omit `revision` on create. Include
a revision on updates, for example `{"values":{"stock":3},"revision":"7"}`,
and use a quoted `If-Match: "7"` for deletion. Send one JSON content type
and use the declared field names exactly once.

If you rely on MFA, review existing administrator tokens and MCP keys.
Revoke and reissue credentials if you cannot confirm how they were issued.
With Access, revoking administrator tokens requires `apitokens.AdminRevoke`.
Without Access, allow `apitokens.ActionRevoke` in `ManagementConfig.Authorize`.
An owner's tokens also require owner status or explicit permission from
`AuthorizeOwnerRevoke`. Keep the same policy when retrying a
[service key rotation](resource-api.md#rotate-service-keys-and-recover-interrupted-operations).

Use private storage for file transfers and a revision column for uploads
and detachments. Migrate the journal and import receipts on the model's
writer. If guests and `BindAccess` callers share an API with a custom panel
prefix, run `operations.ImportMigrations` for both the default prefix
(`""`) and the panel prefix. Review relation lookup permissions.

`Import.Unique` uses batched `WHERE IN` lookups. Declare `Unique` fields
when using `UniqueScope` or `UniqueResolver`. Remove unused callbacks.
Check read access to all compared fields, including unchanged values.
Unrelated hidden records no longer block imports. If disclosing a match
would be sensitive, deny the comparison before lookup with
`AuthorizeFields` or `Import.Authorize`.
Review [host lookups and index requirements](actions-and-data.md#import-performance).

Guest imports and jobs require a trusted `Publication.GuestID`. When
`api.RequiresFreshDecision(ctx)` returns true, bypass cached decisions.
For [background operations](resource-api.md#background-operations) with
native delivery, configure the same durable queues in both processes and
run a worker for every selected queue. For `api/jobstore`, register the
migration and share the application key. Update all workers and schedulers
together before sending queue options. Workers still accept ID-only messages.

Schedule `RedispatchJobs` for recovery. By default the built-in store
allows one retry after 30 seconds for a temporary failure before the handler
starts. Set `Jobs.Retry.Tries` to 1 to disable that retry. A store without
`JobDeferrer` must wait for the six-minute lease to expire and the next
scheduler pass.

## Record the running version

Run these checks in your application module and store the output alongside your
deployment record:

```sh
go list -m github.com/gratiflow/flint-go go.laravel.com
go run . flint:doctor --json
go run . flint:upgrade --json
```

Note your `BasePath`, login mode (`IndependentAuth` vs host login), table
prefix, enabled optional adapters and custom UI workspace directory.

## Update Go callers before changing versions

Always use keyed struct literals (`flint.Config{BasePath: ...}`) rather than
positional literals so newly added optional fields never break compilation.

### Laravel Go `v0.7.0` (`v1.0.0-rc.2+`)

`v1.0.0-rc.2` upgrades `go.laravel.com` from `v0.5.0` to `v0.7.0`. When moving
to `v1.0.0-rc.2+`:

- Update `go.laravel.com` to `v0.7.0` (`go get go.laravel.com@v0.7.0`).
- Replace direct `options.Middleware.Proxies` assignments in host bootstrap code
  with `options.Middleware.TrustedProxies` (or use
  `flint.ConfigureTrustedProxies`, which sets both `TrustedProxies` and optional
  `TrustedHeaders`).
- Compare `numeric.Decimal` values with `.Equal(...)` or `.Cmp(...)` rather than
  `==` (`numeric.Decimal` is non-comparable in `v0.7.0`).
- `crypt.Encrypted[T]` model columns are rejected fail-closed if declared as
  ordinary CRUD fields on `flint.Resource[T]`.

### Modular subpackage layout (`v1.0.0-rc.1+`)

Domain modules moved out of the root `flint` package into focused subpackages
with zero cycles. Update imports when upgrading existing callers:

| Previous root symbol | New subpackage symbol |
| --- | --- |
| `flint.Access`, `flint.AccessConfig`, `flint.AccessPreview`, `flint.ScopeRef` | `access.Module`, `access.Config`, `access.Preview`, `access.ScopeRef` (`github.com/gratiflow/flint-go/access`) |
| `flint.IndependentAuth`, `flint.IndependentAuthConfig`, `flint.SSOProvider` | `adminauth.Module`, `adminauth.Config`, `adminauth.SSOProvider` (`github.com/gratiflow/flint-go/adminauth`) |
| `flint.Profile`, `flint.StaffProfiles`, `flint.ProfileFieldsFromForm` | `profile.Module`, `profile.StaffModule`, `profile.FieldsFromForm` (`github.com/gratiflow/flint-go/profile`) |
| `flint.BackgroundOperations`, `flint.Export`, `flint.Import`, `flint.ExportFile` | `operations.Module`, `operations.Export`, `operations.Import`, `operations.ExportFile` (`github.com/gratiflow/flint-go/operations`) |
| `flint.History`, `flint.AuditSource`, `flint.AuditLog` | `history.For`, `history.AuditSource`, `history.AuditModule` (`github.com/gratiflow/flint-go/history`) |
| `flint.NotificationCenter`, `flint.NotificationPreferences`, `flint.InboxMessage` | `inbox.Module`, `inbox.Preferences`, `inbox.Message` (`github.com/gratiflow/flint-go/inbox`) |
| `flint.QueueMonitor`, `flint.QueueMonitorTarget`, `flint.WorkflowMonitor`, `flint.ModelFields` | `monitor.Queues`, `monitor.QueueTarget`, `monitor.Workflows`, `monitor.ModelFields` (`github.com/gratiflow/flint-go/monitor`) |
| `flint.DashboardWidget` | `dashboard.Widget` (`github.com/gratiflow/flint-go/dashboard`) |
| `flint.ModelOptions[T]` / `flint.WithOptions(...)` | Unified `flint.Resource[T]` |

### Panel, model, MCP and mutation literals

Use keyed fields on `flint.Config`, unified `flint.Resource[T]`, `flint.Grid`,
`flint.GridAction`, `adminauth.Config`, and `resource.Mutation`. Notice the two
MCP packages have distinct roles:

- `github.com/gratiflow/flint-go/mcp` (part of the core module) holds the public
  projection, proposal and developer-metadata types (`mcp.Developer*`).
- `github.com/gratiflow/flint-go/integrations/mcp` is an optional adapter.
  It provides the stdio and Remote OAuth 2.1 MCP server module
  (`flintmcp.New`, `flintmcp.Remote`, `flint:mcp`).

Call `*flint.Panel` operations through its seven sub-facades (`Records()`,
`Access()`, `Auth()`, `Operations()`, `Appearance()`, `History()` and `Inbox()`),
and pass `ClientFS: flintreact.FS()` or `flintvue.FS()` from
`github.com/gratiflow/flint-go-assets/{react,vue}` (or `os.DirFS(...)` for a
custom build):

```go
panel := flint.Config{BasePath: "/office", Client: flint.React, ClientFS: flintreact.FS()}
res := flint.Resource[Invoice]{Key: "invoices", Scope: scope, Authorize: authorize}
input := resource.Mutation{Snapshot: snapshot, Values: values}
```

### Workflow monitor callers

`v1.0.0-rc.1` removes `List`, `Detail` and `Summary` from `monitor.WorkflowConfig`.
Even `rows, err := cfg.Summary(ctx, conn, from, through)` needs migration.
The internal functions are private to Flint.

For operator screens, register [`monitor.Workflows(cfg)`](monitoring-and-observability.md)
with Access. To show totals, enable `DefaultJournalSummary` only with the
built-in, unprefixed SQL journal and no `AllowRun` callback.

For programmatic access the host owns the query and the authorization check.
Use the native workflow store's `List`, `Find` and `Entries` with the same
scenario and per-run restrictions. Keep payloads and raw errors private.
There is no drop-in summary method. If you used `rows[i].Total`, the following
[host example](../testdata/docs/guides/workflow.go) counts one configured
scenario in an inclusive window. Call it only after authorizing the operator
for application-wide counts and pass the journal connection. Keep a per-run
policy in place if required and omit the aggregate.

<!-- source: testdata/docs/guides/workflow.go | func WorkflowTotal -->
```go
func WorkflowTotal(ctx context.Context, cfg monitor.WorkflowConfig, journal *db.DB, name string, from, through time.Time) (int, error) {
    if _, ok := cfg.Scenarios[name]; !ok || !cfg.DefaultJournalSummary || cfg.AllowRun != nil {
        return 0, access.ErrDenied
    }
    q := db.Table("workflow_runs").On(journal.Writer()).
        WhereEq("workflow", name).WhereGe("created_at", from).WhereLe("created_at", through)
    if journal.Dialect() == db.MySQL || journal.Dialect() == db.MariaDB {
        q = q.WhereRaw("cast(workflow as binary) = cast(? as binary)", name)
    }
    return q.Count(ctx)
}
```

### Resource lists

Use keyed fields for `resource.GridFilterLinks` and `resource.GridPresentation`:

```go
resource.GridFilterLinks{
    Key:    key,
    Values: values,
}
```

```go
resource.GridPresentation{
    SummaryFields: summary,
    Layout:        layout,
    Views:         views,
    EmptyState:    empty,
}
```

### Independent sign-in

Pass SSO providers through keyed `Providers` entries on `adminauth.Config`:

```go
adminauth.Config{
    Security:  security,
    Providers: []adminauth.SSOProvider{{Key: "default", Label: "Single sign-on", Adapter: adapter}},
}
```

If you have existing single-provider SSO links from an earlier snapshot, follow
[Upgrade existing SSO links](admin-auth.md#upgrade-existing-sso-links) before
opening traffic.

### Generators

Generators for pages and widgets (`flint:make:page`, `flint:make:widget`)
require an explicit `--auth` flag (`host`, `rbac` or `panel`). New installations
can also run `go run github.com/gratiflow/flint-go/cmd/flint install` before
wiring Flint into `main.go`, and scaffold cell renderers with `flint:make:cell`.
`flint:make:action` now generates `flint.Resource[T].Actions` declarations.
See [CLI commands](cli.md) and [CHANGELOG](../CHANGELOG.md#breaking-changes) for
the full command list and breaking-change migration notes.

## Update the Go modules

1. Install Laravel Go and both Flint modules together.
   ```sh
   go get go.laravel.com@v0.7.0
   go get github.com/gratiflow/flint-go@v1.0.0-rc.6
   go get github.com/gratiflow/flint-go-assets@v1.0.0-rc.6
   ```
2. Update the [optional adapters](integrations.md#install-matching-versions)
   your application uses to `v0.1.0-rc.6`. Include `authhub`, `notifyhub`, `oidc` and `locks` if
   migrating from their older root imports.
3. Run `go mod tidy` and `go mod verify`, confirming no local `replace` rules
   remain.
4. Compile and run your application test suite.

## Keep existing handlers

Route helpers (`flint.GetGrid`, `flint.GetForm`, `flint.Prefix`, `flint.Shell`)
coexist with existing `flint.Route` declarations and `flint.CRUD(...)`. Note:

- Repeated `.Can(...)` calls are cumulative (every listed permission is required).
- `RenderGrid` projects only declared `Columns` from `GridRow.Values`.
- Put row action write metadata (such as revisions) in `GridAction.Body` and
  validate it in your handler.

## Refresh an existing custom client

Skip this section if you use prebuilt `flint-go-assets/{react,vue}`. For
standalone components, see [React and Vue components](ui-components.md#update-a-standalone-package).

Flint publishes React and Vue SDKs as compiled ESM with TypeScript declarations
and Vite HMR support (`vite: ^8.0.0`). `flint:upgrade --apply` replaces a legacy
`file:flint-sdk.tgz` dependency with the npm package. Pin the SDK to the same
version as Flint. The `next` tag can move to a later candidate. Move headless
controller and write-engine imports to `/controllers`.

```tsx
// Moved from '@gratiflow/flint-react' root to '/controllers'
import { createWriteState, type WriteEngine } from '@gratiflow/flint-react/controllers'
```

If you used `computeChartGeometry`, `defaultChartValueFormat`, or
`ChartGeometry` directly from `@gratiflow/flint-{react,vue}`, import them
from `@gratiflow/flint-react-components/ui` (or `@gratiflow/flint-vue-components/ui`) instead.

```sh
go run . flint:upgrade --apply --client=react
cd flint-ui/react
npm install --save-exact @gratiflow/flint-react@1.0.0-rc.6
npm run typecheck:extensions
npm run build
```

For Vue, use `--client=vue`, `flint-ui/vue` and `@gratiflow/flint-vue@1.0.0-rc.6`.
If you import a components package
directly, pin it to the same version.

Keep your `vite.config.ts` and custom pages, fields and widgets. You can enable
`fieldsDir: './fields'`, `cellsDir: './cells'`, and `widgetsDir: './widgets'` in
`flintBuild` for automatic discovery alongside `pagesDir`. Deploy the complete
`dist` directory alongside the upgraded Go binary.

## Automated upgrade matrix policy (`upgradeFrom`)

The `upgradeFrom` list in `testdata/release/versions.json` accepts only earlier
stable tags of the same major version. While the list is empty, the following
command checks the upgrade from commit `129df100` to `HEAD` on SQLite,
PostgreSQL and MySQL.

```sh
make test-upgrade-matrix
```

Do not set `FLINT_TEST_UPGRADE_FROM` to the RC.1 or RC.2 tag. The separate
rehearsal from a candidate tag accepts sources starting at `v1.0.0-rc.3`.
The source commit must be an ancestor of a newer candidate of the same series
or stable `v1.0.0`. This rehearsal does not extend `upgradeFrom` guarantees
or verify publication.

Before publication, fetch the RC.5 tag and check out the clean RC.6 candidate
in the Flint repository. Run the matrix from its root. The test archives the
committed tree at `HEAD` and builds both SDK versions separately. Once RC.6 is
published, fetch its tag and replace `HEAD` with `v1.0.0-rc.6`.

```sh
FLINT_TEST_UPGRADE_FROM=v1.0.0-rc.5 FLINT_TEST_UPGRADE_TO=HEAD \
  FLINT_CANDIDATE_RC=6 FLINT_SDK_VERSION=1.0.0-rc.6 make test-upgrade-matrix
```

## Verify before switching traffic

Apply database migrations and run strict diagnostics against your real
configuration:

```sh
go run . migrate
go run . flint:doctor --strict --json
```

Verify:

- `info.sdkVersion`, `info.sdkFingerprint`, `info.contract` and
  `info.capabilities` in `flint:doctor --json` match your deployed client.
- Guest redirect, authorized staff access, non-staff 403 denial, one allowed
  write, one rejected write and a stale revision check.
- Configured mailers (`MAIL_FROM_ADDRESS` and provider credentials), queue
  workers and any enabled optional adapters.

## Recover from a failed upgrade

Stop new writes if a schema or asset mismatch appears. Roll back the server
binary, worker process and complete client `dist` directory together. A binary
rollback does not undo applied database migrations; restore from your verified
database backup if a migration needs to be reverted, then rerun
`flint:doctor --strict --json`.

For a return to RC.5, pause queue consumers and reconcile pending commands
with the host before resuming them. Restore adapter settings with the web
and worker binaries and assets. Check schemas and ledgers on every connection,
account for any writes since the backup and repeat the sign-in and permission
checks before reopening traffic.
