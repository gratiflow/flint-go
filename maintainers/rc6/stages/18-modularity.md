# 18 · Keep packages independent

## 18.1 · Decouple `dashboard` from `mcp`

- [ ] Replace the process-global `panelbridge.Current().CountResource` call in
  `dashboard/dashboard.go` with a request-context hook in `internal/panelweb`
  (matching `CountMetric`), removing `dashboard`'s import of
  `internal/panelbridge` and its transitive `mcp` dependency while preserving
  existing metric signatures, resource counts, request identity, scope and
  preview rules. Keep `datagrid` and `form` independently installable without
  artificially breaking `dashboard`'s `panelweb` alignment.

## 18.2 · Isolated SSO stores and named Laravel connections

- [ ] Add optional `Connection string` to `authhub.Config` using native
  `db.From(ctx).Connection(name)` alongside `PostgresSchema`. Verify two
  isolated administrative SSO stores alongside legacy web sessions, lazy
  discovery, failure and retry, migration names, logout and separate
  providers. Preserve the Stage 10 PostgreSQL `search_path` fix and avoid
  cross-database atomicity claims.

## 18.3 · Preset and extension examples (linked into Stage 19)

- [ ] Refresh driver and provider examples for Laravel Go v0.7.0 (using only
  public Laravel Go APIs for clean future v1.0 upgrades). Show `Shell`,
  `BaseModules` and `FullModules`, explicit opt-outs, optional mail and
  invitations, and a reusable module with a route, settings, diagnostics and
  SDK extension. Compare explicit composition with the corresponding preset
  and verify disable/restore without data loss.

## Test allocation

- **Go unit**: two panels in one process, request reuse, missing context and
  an automated `go list -f '{{.Deps}}'` assertion confirming `dashboard`
  excludes `mcp` and `datagrid`/`form` stay standalone; unit tests for
  `authhub.Config{Connection}` and preset parity.
- **SQL matrix**: SQLite + disposable PostgreSQL + MySQL cases for
  `integrations/authhub` covering named `Connection`, `PostgresSchema`,
  `search_path` restoration and isolated ledgers.
