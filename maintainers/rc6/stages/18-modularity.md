# 18 · Keep packages independent and improve account security

## 18.1 · Decouple `dashboard` from `mcp`

- [x] Replace the process-global `panelbridge.Current().CountResource` call in
  `dashboard/dashboard.go` with a request-context hook in `internal/panelweb`
  (matching `CountMetric`), removing `dashboard`'s import of
  `internal/panelbridge` and its transitive `mcp` dependency while preserving
  existing metric signatures, resource counts, request identity, scope and
  preview rules. Keep `datagrid` and `form` independently installable without
  artificially breaking `dashboard`'s `panelweb` alignment.

## 18.2 · Isolated SSO stores and named Laravel connections

- [x] Add optional `Connection string` to `authhub.Config` using native
  `db.From(db.Connection(ctx, name)).Writer()` alongside `PostgresSchema`. Verify two
  isolated administrative SSO stores alongside legacy web sessions, lazy
  discovery, failure and retry, migration names, logout and separate
  providers. Preserve the Stage 10 PostgreSQL `search_path` fix and avoid
  cross-database atomicity claims.

## 18.3 · Preset and extension examples (linked into Stage 19)

- [x] Refresh driver and provider examples for Laravel Go v0.7.0 (using only
  public Laravel Go APIs for clean future v1.0 upgrades). Show `Shell`,
  `BaseModules` and `FullModules`, explicit opt-outs, optional mail and
  invitations, and a reusable module with a route, settings, diagnostics and
  SDK extension. Compare explicit composition with the corresponding preset
  and verify disable/restore without data loss.

## 18.4 · Account security

Keep [host sessions](../../../docs/host-application.md#host-session-two-factor-authentication)
and [independent administrator accounts](../../../docs/admin-auth.md) separate.
Use public Laravel Go v0.7.0 APIs and existing Flint modules. The host owns
recovery policy, session storage and notifications.

### Recover access and manage sessions

- [x] Offer “I lost my phone” and a way to replace an authenticator under
  mandatory 2FA. Verify the owner before replacement. Keep the old factor
  valid until the new one is confirmed, even on cancellation, expiry or
  failure. If the host must handle replacement, link to its verified recovery
  flow. Never temporarily disable required 2FA.
- [x] Warn when two or fewer recovery codes remain and offer regeneration.
  Notify the owner through the host after a committed factor change. Keep
  QR secrets, recovery codes and proofs out of notifications, Inertia props,
  history, logs and persisted drafts.
- [x] Let host users confirm their password and sign out other devices via
  `auth.LogoutOtherDevices`. Keep the current session and API tokens active.
  Show active devices only when the host supplies them. Label SSO provider
  logout separately so the menu describes what the provider can guarantee.
- [x] On a host password change, explain that existing personal API tokens
  remain valid and offer “Revoke all my API tokens”. Report any revocation
  failure separately from the password change. Preserve independent token
  invalidation on account security version changes.

### Confirm sensitive actions and limit access

- [x] Let the host require recent confirmation for role and permission
  changes, administrator deletion, sensitive exports and custom actions.
  Demonstrate `auth.RequirePassword` with a configurable window (for example,
  15 minutes) and the equivalent policy for independent accounts. Keep existing
  per-action checks. Recheck authorization on submission and never replay a
  write automatically after confirmation.
- [x] Compare login and code limits in both modes. Document the scope and
  retry time of each limit, verify the response when it is reached and
  confirm that a pending second factor does not count as a bad password.
- [x] Default the starter to explicit scopes and finite token lifetimes in
  both settings and `POST /api/tokens`. Keep the 30-day default. Allow
  `*` and non-expiring tokens only by explicit host opt-in. Preserve existing
  tokens and the library's configuration options.

### Document host integration

- [x] Add runnable EN/RU examples for `auth.Attempt` and direct sign-in via
  `auth.LoginWithTwoFactor`, including after password reset. Show when to
  use browser sessions, scoped API tokens and separate revocation controls.
- [x] Explain in both languages how to set `ASSET_URL` at build time and
  runtime for the host's Vite build. Show where the prebuilt panel loads
  `/vendor/flint/` assets through `vendorAsset` and how to verify both URLs.

## Test allocation

- **Go unit**: two panels in one process, request reuse, missing context and
  an automated `go list -f '{{.Deps}}'` assertion confirming `dashboard`
  excludes `mcp` and `datagrid`/`form` stay standalone; unit tests for
  `authhub.Config{Connection}` and preset parity.
- **SQL matrix**: SQLite + disposable PostgreSQL + MySQL cases for
  `integrations/authhub` covering named `Connection`, `PostgresSchema`,
  `search_path` restoration and isolated ledgers.
- **18.4 Go and shared TypeScript units** cover confirmation expiry, retry
  limits, zero to three remaining codes, replacement cancellation, duplicate
  submissions, notification timing and token defaults in both entry points.
- **18.4 Laravel requests** verify that direct sign-in waits for an enrolled
  user's second factor and that replacement retires the old codes. With two
  sessions and a token, verify that signing out other devices preserves the
  current session and token. Test both choices for token revocation and a
  partial failure. Denied or expired confirmation must produce no mutation.
  Check the documented host and panel asset URLs on a rendered page.
- **18.4 React and Vue** extend `accounts.spec.js` and `api-tokens.spec.js`
  for keyboard access, focus, EN/RU labels and secret removal on navigation.

## Acceptance evidence

- `dashboard/dashboard_test.go` checks missing, reused and independent request
  contexts. `e2etest/dashboard_widgets_test.go` and `e2etest/role_preview_test.go`
  exercise counts with the viewer's record scope and preview permissions.
  `dashboard/dependencies_test.go` checks production imports via `go list`.
- `integrations/authhub/named_store_sql_integration_test.go` runs in the existing
  SQLite, PostgreSQL and MySQL cases. Two providers share a host with native
  sessions. The fixture checks the first discovery failure, retry, migration
  identities, separate cookies and local logout. The PostgreSQL cases also
  exercise restoration of the migration connection's search path.
- `TestPresetRouteParity` and `TestPresetInvitationPolicy` compare the mounted
  routes and module IDs and check opt-ins. The [catalog example](../../../examples/starter/web/testdata/catalog/module.go)
  adds a settings link and schema diagnostics to a reusable SDK extension.
  `TestCatalogExtensionDiagnostics` exercises missing and partial schemas,
  including the host's active scope. `TestCatalogExtensionDiagnosticsPostgres`
  checks quoted column names against PostgreSQL metadata from a test driver.
  `TestConsumerModuleResources` checks data after disabling and restoring the
  module. `catalog-package.spec.js` checks both installed SDK clients.
- [Host login examples](../../../host_login_test.go) exercise password login
  and reset with and without a second factor. A Laravel request verifies
  that an outstanding challenge leaves the panel closed. A rendered Vite
  manifest and panel document distinguish the CDN from the request origin.
  `TestSharedSecurityPagePreservesRoutePolicies` registers independent owners
  of one component and checks access to each route.
- `examples/starter/host_security_test.go` checks two sessions and an API
  token across other-device logout, both password-change choices and a
  separate revocation failure. `bootstrap/host_security_test.go` covers an
  optional device directory and form constraints. `host_security_tokens_test.go`
  exercises both issuance paths, their different day ranges and the two
  independent policy switches.
  `scripts/test-starter-token-upgrade.py` runs two real starter binaries to
  verify the old token's owner, scope and revocation after migration.
- `TestStarterHostTwoFactorFlow` mounts host security, 2FA and recent
  confirmation together. A Laravel browser checks the recovery link on
  both documents and reads the owner's inbox after enable and disable.
  `TestFactorNotificationsAfterCommit` distinguishes commit from rollback
  and checks that one activation produces one notification.
- `internal/adminauth/factor_management_test.go`, `factor_view_test.go`
  and `e2etest/admin_two_factor_test.go` cover the last code, warnings for
  zero to two, expiry, cancellation, retry, replacement, regeneration,
  session rotation and the owner recovery proof. `TestSocialMFA` and
  `TestExternalLoginRequiresCurrentEmail` exercise recovery after Social
  sign-in, with and without a pending email check. `twofactor_limits_test.go`
  and `TestIndependentPasswordAndCodeLimits` verify the [rate policies](../../../docs/admin-auth.md#login-and-verification-limits)
  and the end of the challenge on the fifth wrong code.
- `e2etest/recent_confirmation_test.go` exercises host and independent
  accounts, password whitespace, partial locale changes, MFA, SSO and
  account version changes. `access.test.ts` checks that the editor keeps
  the draft and prompts the user to confirm and resubmit. `TestRecentConfirmationStarter`
  uses the [configured policy](../../../examples/starter/bootstrap/recent_confirmation.go)
  to test the actual access, order, download and gallery routes.
- `guest.test.ts` checks cleanup and safe restoration. `accounts.spec.js`
  and `api-tokens.spec.js` need a browser for keyboard focus, language
  changes, document navigation and back/forward history on both clients.
  The latter supplies both SSO menu variants and a partial revocation
  result on a password-authenticated host. The server handles the settings
  form and the locale reload. `TestIndependentSSOLogoutMenu`
  checks the menu offered by actual provider configurations.
