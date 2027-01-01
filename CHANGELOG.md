# Changelog

All notable changes to Flint are documented in this file.

## Unreleased

### RC.6 candidate

Go 1.27.5, Laravel Go `v0.7.0` and client contract `9` stay in place.
Follow the [upgrade and rollback guide](docs/upgrading.md) for the coordinated
core, assets, SDKs and adapter versions.

- Reuse named Laravel handlers with `flint.FetchTo`. React and Vue expose typed pre-dispatch refusals, keep the last successful read during temporary outages and clear sensitive state on session changes.
- Reconcile uncertain commands using the host's saved result. Independent sections preserve newer edits during a save. Public controls cover one-time values, history, drawers and resumable uploads.
- Show a user's external jobs alongside panel operations. Rebuild custom clients with `externalOperations` before connecting an external source. The host owns execution and retry policy.
- Isolate AuthHub migrations and named stores. Review existing migration ledgers before changing connections. Optional settings cover factor recovery, sessions, API tokens and recent confirmation for sensitive actions.
- Check installed versions, SDK fingerprint, client requirements, assets, host translations and route declarations with [`flint:doctor`](docs/cli.md#check-an-upgrade). See the [extension examples](docs/go-api.md#find-an-extension-by-task).

- React and Vue show simple queue jobs as labeled values on narrow screens. Operators can switch to a scrollable table. Actions no longer cover the status. Standalone DataGrid supports optional column `priority` and `narrowBreakpoint="fit"`. Its default breakpoint remains 640 pixels. Rebuild custom clients for these layouts and the completed Russian labels.
- Hosts can narrow access to individual [monitoring sources](docs/monitoring-and-observability.md#queue-monitor) with `monitor.QueueTarget.Policy` and optional `Authorize` callbacks on `monitor.ExternalQueueAdapter`, `monitor.QueueSnapshotSource` and `monitor.HealthSource`. Existing permissions still apply. Use named fields in Go struct literals. Built-in queue and health messages use the panel language. Custom summaries keep their original text.
- Access now builds starter roles and permission templates from registered resource operations and explicit panel permissions. A custom permission ending in `.update` no longer makes it into the resource editor by accident. Existing roles keep their saved permissions. Review roles created with older templates and rebuild custom React and Vue clients to preview the changes before applying a template.
- Applications can supply named sets through [`access.Config.PermissionTemplates`](docs/access.md). Use named fields in Go struct literals. A set is offered only when all its permissions are assignable. Applying it changes the draft and saving still checks current access. No migration is required.
- The optional [dictation adapter](ui/speech/README.md) is packaged separately as `@gratiflow/flint-speech@1.0.0-rc.6` for custom React and Vue panels. It coordinates microphone access across tabs with Web Locks and retries local transcription once if streaming fails during capture.

## [v1.0.0-rc.5]

Flint RC.5 lets applications compose resource lists and widget pages, reuse fields in action forms and customize translations and inbox messages. It keeps Go 1.27.5, Laravel Go `v0.7.0` and client contract `9`.

### Highlights

- Use `panelFetch` for requests from a custom React or Vue page. Protect unsaved edits with [`useDraftGuard`](docs/custom-pages.md#protect-an-editor-with-usedraftguard).
- Reuse field definitions with `fields.ForAction` and recalculate values, choices and errors in single-record action forms with `ResolveForm`.
- Compose a [resource list](docs/sdk.md#compose-a-resource-list) with `useResourceList`, or combine independent lists, actions and other widgets on [one Go page](docs/custom-pages.md#build-an-order-desk-in-go).
- `fields.TextTool` lets an optional React or Vue slot insert text into a native resource or single-record action field. The separate `@gratiflow/flint-speech` adapter provides local dictation. Rebuild custom clients to enable it. Existing forms and older clients retain manual entry.
- React and Vue expose `useNotificationSummary` and `useOperationSummary` for custom links and badges. They share the built-in controls' requests. Rebuild custom clients to bind operation list reads to the current owner and partition. No migration or client contract change is required.
- `useTusUpload` accepts an optional `onSession` callback for newly created and resumed uploads. Uploads that omit `chunkSize` now send the file using the transport default.
- `panel.Inbox().WithText` prepares a title and optional body for each admitted recipient before delivery or queueing. Existing calls keep literal text and the same job format.
- Field and component labels now win over panel messages, including a base-language label competing with a regional dictionary. Panel messages win over Laravel translations on guest screens, early errors and resource pages. Review any overlapping keys when upgrading.
- React and Vue preserve SDK registrations across language changes. Rebuild custom clients for live updates to widget titles and filter choices. No new migration or client capability is required.

### Fixes

- Action dialogs retire stale grants when a button changes records. A late conflict cannot reopen the previous record's form. Search fields display prefilled values, and widgets can retry after access returns.
- Server errors keep the resolved language. Expired sessions clear both personal centers and open operation previews.
- Resumable uploads keep the saved URL after temporary failures. Errors omit private transport details. Text tools respect revoked field permissions and preserve the operator's next selection.

### Upgrading from RC.4

No new database migrations are required. Install `flint-go` and `flint-go-assets` at `v1.0.0-rc.5` and the adapters you use at `v0.1.0-rc.5`. Rebuild custom clients with SDK `1.0.0-rc.5`. A form using `ResolveForm` requires `actionFormState` in the client manifest. Widget pages require `Flint/Widgets`.

Use named fields in Go struct literals when a type gains fields, including `flint.ActionEffect`. With independent login, review [session rules for custom routes](docs/routing.md) and opt into the site session only where needed. For custom TUS endpoints, return `Upload-Length` and `Upload-Offset` on HEAD. A successful PATCH must return 204 and the exact new offset.

## [v1.0.0-rc.4]

Flint RC.4 adds [record selection and confirmation plans](docs/actions-and-data.md#select-records-and-calculate-the-effect-of-a-command) to `CollectionAction`. It keeps Go 1.27.5, Laravel Go `v0.7.0` and client contract `9`.

### Highlights

- Choose checked records, all pages matching the current filters or all accessible records. `AllAccessibleRows` removes search and default filters while keeping mandatory scope, access checks and trash mode. Handlers receive one selection and can read it in batches.
- Use `Plan` to calculate the effect of a command before confirmation, with or without a selection. Flint rechecks the request and record revisions before `Apply`. The application checks `PlanVersion` atomically with the write.
- Use `DescribeCollectionAction` and `CollectionActionButton` on custom React and Vue pages. Custom list handlers declare their selection rules through `SelectionSource` or opt into `ResourceSelection()`.
- After a lost response, operators can retry only commands marked `Idempotent`. Applications deduplicate the original request ID and can return a saved result with `LookupResult`.

### Upgrading from RC.3

Existing `Run` actions keep their behavior. To enable the new actions, install matching prebuilt assets or rebuild custom clients with SDK `1.0.0-rc.4` and the `collectionActionPlans` capability. Selections stay in memory unless you configure `MemoryThenTempFile` on the panel. This update adds no database migrations.

## [v1.0.0-rc.3]

Flint RC.3 builds on `v1.0.0-rc.2` with Go 1.27.5, Laravel Go `v0.7.0` and client contract `9`. Use matching prebuilt assets or rebuild custom clients with SDK `1.0.0-rc.3` to use the new panel behavior.

### Highlights

- **Panel routes and handlers.** Override the path, supported HTTP method or handler of a single CRUD operation with `Resource.Routes` and `Resource.Handlers`. Typed callbacks keep the panel response format. A Laravel Go HTTP handler takes responsibility for data access checks and the response. Existing REST and MCP operations keep their own configuration.
- **Record actions.** Use `AuthorizeIndependently` to grant a specific command without general update access. Record scope, read-only mode and field restrictions still apply.
- **Action forms.** Use select, multiselect and write-only password fields in commands. `PanelActionForm` exposes the form for custom pages. Collection handlers can opt into `[]string` with `fields.CollectionAsSlice()`. The default remains a string.
- **Dashboard counts.** `Metric.CountFrom` uses one filtered `ResourceLink` for the count and the list link, respecting the operator’s access.
- **React and Vue.** Replace an individual form control, grid cell or row action by key while keeping the surrounding component.

### Fixes

- Embedded workers start the first recovery pass immediately. Enabled tasks run in order, starting with administrator invitations, followed by Laravel workflows and operations maintenance. Laravel’s workflow recovery delay still applies.
- Collection commands no longer show an empty selection count. Bulk actions retain the selection summary. Russian invitation screens now translate the password and SSO controls.

### Verification

- The test suite runs external SQL cases separately from Go and SQLite tests and shares setup across browser checks while verifying each consumer independently.

## [v1.0.0-rc.2]

Additive release candidate built on `v1.0.0-rc.1` (Go 1.27.5, Laravel Go `v0.7.0`, zero breaking Go or npm SDK API changes).

### Highlights

- **Stateless Resource API & independent administrator tokens.** Added `api.New` and `api.Publication` to expose selected CRUD operations and fields through Laravel Go with or without a panel. Optional `api/settings` lets operators narrow access per publication. `apitokens.IndependentModule` and `flint.WithIndependentAPITokens` let independent administrators issue expiring, scoped tokens stored separately from host user tokens. Starter demonstrates both login modes at `GET /api/catalog/sellers`.
- **Service keys & OAuth delegation.** Added `api/keystore` and `api/servicekeys` for integration clients, with React and Vue settings screens and key rotation that rolls back on confirmation timeout by default. Added `api/delegation` for user consent with authorization code and PKCE S256, or verification through an external provider via token introspection.
- **Resource operations over REST.** Added `Publication.Endpoints` for relations, actions, custom commands, bulk edits, trash, history comparison and restoration. Hosts can also enable private file uploads, downloads and detachment, CSV and XLSX export, import preview and confirmed apply, and durable background jobs with status and result endpoints.
- **Import checks & batched queries.** In the panel and API, `Import.Unique` now looks up candidate values after `BeforeSave` in batches. Unrelated hidden rows no longer block imports. Added `UniqueScope` and `UniqueResolver` for host lookups. Batched REST selections, service key reads and publication seeding. REST lists now fetch an extra row for `hasNext` and skip the count query even when the panel uses counted pagination.
- **Pull request checks.** Pull requests to `main` now run only the lightweight Go unit tests in `make test-ci`. The full development and release checks remain local under `make check` and `make verify-release`.
- **Panel presets & onboarding (`BaseModules` / `FullModules`).** Added `flint.BaseModules(opts...)` (new default preset for `flint:install --preset=minimal|base|full`) and `flint.FullModules(opts...)` with granular `Without*` opt-outs, explicit `WithAppearancePolicy` (keeping global branding read-only in `BaseModules` without `Access` until opted in), fixed `flint:install --preset=full --auth=host` scaffolding (`WithAccess` + `panel.Run` + `flint:admin:access:bootstrap`), one-line `flint.WithSQLInspector(...)` (`flint.inspector.view`, `flint.inspector.debug`), idempotent `panel.InstallOptions(&options)`, Null-Object `telemetry.Observer` (`Config.Observer`), `flint.ConfigureTrustedProxies` (`ProxyOff`, `ProxyExplicit`, `ProxyDokploy`), `flint.Config.DisableHomeLink`, `flint.RelocateNavigation`, and brand asset routes scoped under `<BasePath>/_brand/{light,dark}`.
- **Expanded `flint:doctor` & extension checks.** Added feature-availability diagnostics, explicit `flint.operations` worker/maintenance checks, expected SSO callback URLs, HTTPS/`APP_URL` checks, SQL Inspector listener verification, `Module.DoctorChecks`, additive `Contract = 9` client capability guards for new RC.2 UI features, and `resource.UploadDoctorChecker` (used by `integrations/gouploads` to inspect tables and `files_slug_idx` uniqueness without importing the adapter into core).
- **Granular `Access` permissions, starter roles, `PasswordHasher` & Access UI.** Added `access.AdministratorsView`, `access.AdministratorsCreate`, `access.AdministratorsUpdate`, `access.AdministratorsDelete`, `access.AssignmentsManage`, `access.RolesView`, and `access.RolesManage` with privilege-escalation guards across SQL write locks, trash/restore, and invitation workflows; opt-in `SeedStarterRoles` (`administrator`, `editor`, `viewer`) across all four bootstrap paths; opt-in `adminauth.PasswordHasher` (`NewPasswordHasher`, `PasswordHasherFromEnv` via `FLINT_PASSWORD_HASH=bcrypt|argon2id`) verifying both bcrypt and PHC Argon2id with transparent rehash on login; role permission templates, inline `DisplayName` updates for non-owners, and inline role-member management in React and Vue.
- **CRUD hooks, actions, Inbox broadcasts, fields & typed settings.** Added `BeforeSave` (compatible with HMAC `BatchEdit`/`Import` plans), `AfterCommit`, `CollectionActions`, audited `PanelActions` (`PanelActionURL`), `ReadOnly` / `DisableCreate` / `DisableUpdate` / `DisableDelete` flags, `flint.AuditLogDefaults()`, `Module.DefaultAuthorize`, `Inbox().NotifyRole` / `QueueRole` / `NotifyAdmins` / `QueueAdmins`, `fields.Password` (strict write-only with keep-on-blank on update), `fields.JSONObject[T]`, `flint.TypedSettingsPage[T]`, `fields.MoneyMinor` (`int64` minor units on the wire with `Currency` / `CurrencyColumn` and deterministic two-pass `DecimalMoney` import), `fields.ScaledInt`, `fields.Bytes`, `fields.DurationMs`, and validated `flint.Icon*` constants.
- **Single-binary workers, external queue adapters, Health monitor, SMTP & strict `SSOOnly`.** Added opt-in `flint.WithEmbeddedBackground` (`HostServer`-only with graceful `DrainTimeout` and explicit `OperationsMaintenance: true`), custom connection/queue routing for `admininvite` and `inbox.Options`, `monitor.Queues` without Laravel targets via `monitor.ExternalQueueAdapter` (`queues:retry`, expandable attempt history, and audit logging), lightweight `monitor.Health` (`monitor.HealthSource` and `monitor.QueueHealthSource`), built-in `authmail.SMTPTransport` / `authmail.Laravel("smtp")` with retry classification, `CAFile` and `PostgresSchema` in `authhub`, `CAFile` / `RootCAs` in `oidc`, strict `adminauth.SignInSSOOnly` (no email auto-linking, `FirstAdminSetupToken` / `OwnerSSO`, `AcceptSSO`, SSO re-auth for MCP keys and secondary links, immediate password-session revocation), `LogoutMode` (`LogoutLocal` / `LogoutProvider` / `LogoutChoice`), and `AuthorizeSSO`.
- **DataGrid row click, `dashboard.Table`, public `useTusUpload` & `<MediaPreview />`.** Added `RowClickOff` / `RowClickNavigate` / `RowClickDrawer` on DataGrid and CRUD lists, `dashboard.Table(key, title)` widgets, and exported `useTusUpload` and `<MediaPreview />` (`image`, `audio`, `video`, `pdf`, retry/refresh) across `@gratiflow/flint-react` and `@gratiflow/flint-vue` (also wired into stock CRUD detail previews with `Preview: "pdf" | "audio"`).
- **Reduced Go generic compile footprint & low-memory Docker builds.** Eliminated redundant `store[X]` instantiations in `internal/laravelmodel` for action inputs and repeaters, moved optional Export/Import/History engines to lazy bindings (preserving compatibility for both constructors and struct literals), extracted non-generic compilation and metadata helpers (`-26.5%` Starter compile RSS, `-42.7%` on 22-model actions+repeaters with zero public API changes), added the opt-in `FLINT_LOW_MEMORY_BUILD=true` / `GOMEMLIMIT` Docker & Dokploy build profile (verified on 2–4 GiB zero-swap Linux containers), and documented multi-package scaling for large host panels.
- **Laravel Go `v0.7.0` upgrade & native framework adoption.** Upgraded all modules and release pins from `go.laravel.com v0.5.0` to `v0.7.0`, migrated `Middleware.Proxies` to `Middleware.TrustedProxies` and added `ProxyConfig.TrustedHeaders`, added safe non-comparable `numeric.Decimal` comparison in write and reactive pipelines, rejected `crypt.Encrypted[T]` model columns fail-closed in public CRUD fields, enabled native relationship aggregate sorting (`OrderByCount`, `OrderBySum`, `OrderByAvg`, `OrderByMin`, `OrderByMax`) on offset/load-more pagination (keeping `exists` and `datagrid.Cursor` unsortable and honoring `AuthorizeFields`), adopted `storage.DeleteMany` batch cleanup in `integrations/mediaresizer`, and replaced `github.com/boombuler/barcode` with `github.com/skip2/go-qrcode` shared with Laravel Go `v0.7.0`.
- **Host-session 2FA & Sanctum-backed API tokens.** Added opt-in `flint.TwoFactor[U]` / `flint.TwoFactorChallenge[U]` / `flint.WithTwoFactor[U]` for host-session TOTP and recovery codes with document-boundary secret rendering and optional `Required: true` enforcement (mutually exclusive with `adminauth.Module`); added the `github.com/gratiflow/flint-go/apitokens` package (`Module[U]`, `AdminModule`, `View`/`Revoke`/`Prune`, `SearchOwners`, `ResolveOwners`, `flint.WithAPITokens[U]`, `flint.WithAPITokenManagement`) with React 19 and Vue 3.5 settings screens, one-time plaintext JSON issuance, and an opt-out demo Bearer API in `examples/starter` (`FLINT_DEMO_API_TOKENS`, `FLINT_HOST_2FA`, `FLINT_HOST_2FA_REQUIRED`).

### Fixed

- Independent administrator tokens and MCP keys use the factors confirmed at issuance. Panel owners' administrator tokens now have a separate revocation policy.
- OAuth closes incomplete consent attempts and revokes the linked live grant when a repeated code exchange passes the client, redirect URI and PKCE checks. Guest reads, job status and results follow current operation permissions.
- REST writes validate the JSON body and revision before mutation. Bulk writes check every selected record and relation before the first write hook.
- Import checks respect PostgreSQL `citext`, MariaDB collations and nullable embedded fields. Concurrent publication setup preserves operator changes on MySQL.
- API tokens, MCP keys and service keys share an inline one-time display in React and Vue. A rotation replay must request the same effective policy.
- The local release report checks publication browser tests, the Starter token upgrade and the required public packages.
- Fixed dynamic `CurrencyColumn` resolution during `DecimalMoney` CSV/XLSX imports via two-pass row decoding and explicit `Import.Fields` validation.
- Fixed file-replacement and delayed-cancellation race conditions in `createTusUploadController` (`useTusUpload`) and preserved root/branch truncation indicators across expand/collapse and search reset in `TreePicker`.
- Restored relationship aggregate loading, `DisplayUsing` formatting, and operation-aware editability checks for `BelongsTo`/`MorphTo` choices inside `Repeater` child rows.
- Rejected `fields.Float` relationship aggregates backed by signed integer model fields at `Compile()` time instead of failing at runtime during `List`.
- Distinguished unknown (`nil`) counts from measured zero in `monitor.QueueHealthSource` snapshot checks so empty snapshots report `HealthSkipped` instead of `HealthOK`.
- Separated non-queue runtime/maintenance telemetry observations (`Snapshot.Runtime`, `flint_runtime_events_*`) from queue job attempt metrics (`Snapshot.Jobs`, `flint_queue_attempts_*`) and prevented double-counting of embedded queue workers.
- Deferred strictly server-only checks out of `Panel.Register()` into `RunServerRuntime` / `flint:doctor` so host CLI commands run cleanly under any `APP_URL`, and accepted Laravel Go `v0.5.0+`'s default empty `WORKFLOW_STORE` outside `testing`.
- Hardened `RunServerRuntime` to return an error when a module `ServerRuntime` returns `nil` without calling `next(ctx)`.
- Normalized MCP batch retry attempts per committed batch and classified transient vs terminal `Scope.Restore` failures in `internal/modules/operations/mcp.go`.
- Enforced `VerifiedPrincipal` inside `dashboard` widget builders and preserved `ErrRetry` on pre-`DATA` SMTP/network failures in `authmail`.

### Migration notes

- [Resource API](docs/resource-api.md) modules are opt-in. Run migrations for the modules you enable. For managed publications, explicitly allow new operations and enroll a new credential to grant wider access. Existing grants keep their original limits.
- Use private storage for file transfers and a revision column for uploads and detachments. Before enabling import writes, run the journal migrations and `operations.ImportMigrations(prefix)` on the model's write connection. Guest imports and jobs require a trusted `Publication.GuestID`.
- A denied uniqueness check can reveal that a matching value exists. For sensitive fields, deny the comparison before lookup with `AuthorizeFields` or `Import.Authorize`. See [import performance](docs/actions-and-data.md#import-performance).
- For hosts following the development branch, review [REST write requirements, token policies and job recovery](docs/upgrading.md#optional-resource-api-modules). Job stores with the original five methods still work.

## [v1.0.0-rc.1]

First pre-release candidate published under `github.com/gratiflow/flint-go`, `github.com/gratiflow/flint-go-assets`, and `@gratiflow/flint-*` on Laravel Go `v0.5.0`.

### Highlights

- **Modular root package decomposition.** Split domain modules out of the root `flint` package into focused, cycle-free subpackages: `access`, `adminauth`, `profile`, `operations`, `history`, `inbox`, `monitor`, `dashboard` and `authmail`. Updated all built-in modules, examples, integrations, test fixtures and generated API docs.
- **Eloquent CRUD lifecycle & dashboard metrics.** Aligned standard CRUD with a 4-layer Laravel Go model lifecycle and added relationship aggregates (`Count`, `Sum`, `Avg`, `Min`, `Max`) alongside dashboard metric helpers (`dashboard.CountModel`, `dashboard.SumModel`, `dashboard.AvgModel`, `dashboard.TrendCount`, `dashboard.TrendSum`).
- **UI, SDK & screen parity.** Exported `RowActions` from the SDKs, added `Date`, `Checkbox` and `MultiSelect` filters to `StandaloneGrid`, implemented full-page `ModeFullPage` `ShowPage` across React 19 and Vue 3.5 with layout parity, hardened RichText link validation, prevented `ColorField` overflow at 320px viewports, and defaulted starter SSO labels to `SSO` (`FLINT_SSO_LABEL`).
- **Symmetric bilingual documentation (38↔38).** Consolidated English (`docs/`) and Russian (`docs/ru/`) guides into 38 matching chapters with updated redirects, `context7.json`, examples, integration READMEs and regenerated `reference/` docs.
- **Parallel cached CI workflow.** Split `.github/workflows/fast.yml` into a `scope` job and parallel module-scoped Go test, Go lint/vet, UI, script and docs jobs with isolated caches, checksum-verified prebuilt `golangci-lint` (`scripts/install_golangci_lint.py`), opt-in incremental `vue-tsc` and non-cancelling `main` cache warming while preserving full test and lint coverage.
- **Decoupled prebuilt UI assets (`flint-go-assets`) & 8 optional adapters.** Prebuilt React 19 and Vue 3.5 bundles ship in the zero-dependency module `github.com/gratiflow/flint-go-assets/{react,vue}`; optional adapters (`analytics`, `authhub`, `gouploads`, `locks`, `mcp`, `mediaresizer`, `notifyhub`, `oidc`) ship at `v0.1.0-rc.1`.

### Breaking changes

- **Root `flint.*` domain modules moved to subpackages.** Migrate `flint.Access*` to `access.*`, `flint.IndependentAuth*` / `flint.SSOProvider` to `adminauth.*`, `flint.Profile*` / `flint.StaffProfiles` to `profile.*`, `flint.BackgroundOperations` / `flint.Export*` / `flint.Import` to `operations.*`, `flint.History` / `flint.Audit*` to `history.*`, `flint.NotificationCenter` / `flint.NotificationPreferences` / `flint.InboxMessage` to `inbox.*`, `flint.QueueMonitor*` / `flint.WorkflowMonitor` / `flint.ModelFields` to `monitor.*`, and `flint.DashboardWidget` to `dashboard.Widget`.
- **Unified `flint.Resource[T]`.** Replace `flint.ModelOptions[T]` / `flint.WithOptions(...)` with fields directly on `flint.Resource[T]`.
