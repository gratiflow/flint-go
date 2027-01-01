# 12 · Readable tables and authorized monitoring

## 12.1 · Queue and monitor tables

- [ ] Fix mid-word header wrapping in `ui/src/shared/style.css` (keep `th` on
  `overflow-wrap: break-word; word-break: normal` while allowing `td` values
  to wrap) and remove unconditional sticky `[data-actions]` overlap on narrow
  viewports.
- [ ] Choose layout by container width. For narrow action tables pair each
  visible value with its translated header and place actions after the data.
  Offer Adaptive and Table modes, remember the operator's choice per panel
  in this browser and tolerate unavailable storage. Keep wide screens stable.
- [ ] Keep complex rows with attempt history or multiple links accessible in
  a scrollable table. Avoid sticky overlap and duplicate focusable actions.
  Check long labels, empty actions, keyboard access and zoom.

## 12.2 · Standalone DataGrid

- [ ] Fix mid-word header wrapping in `ui/src/datagrid/grid.css` so `th`
  preserves whole short headings while `td` stays wrappable.
- [ ] Keep a two-mode adaptive contract (scrollable Table and Compact card,
  never silently hiding columns inside Table mode). Add optional `priority`
  on `GridColumn` to order automatic `summaryFields` when `summaryFields` is
  omitted, and support opt-in container-fit switching (`narrowBreakpoint`,
  defaulting to `640` for compatibility, with `'fit'` comparing visible
  `minWidth` sum to container width).
- [ ] Preserve explicit `summaryFields`, saved `GridLayout`, sorting,
  selection, editing, operator mode toggles and standalone imports. Never
  recover a policy-hidden value from the row payload when composing summary
  or expanded details.

## 12.3 · Built-in translations

- [ ] Cover the 21+ catalog gaps found across Health, roles, member
  assignment, media and PDF previews, tags, sign-out and key issuance. Keep
  private guest translations on their existing server path. Preserve
  application overrides.
- [ ] Replace hardcoded English formatting in `monitor` (`queue_health.go`,
  `external_queues.go` attempt-count notes, `health_module.go` page and
  dashboard widget readings, `queue_jobs.go`) with structured translation
  keys and parameters. Preserve user-supplied descriptions verbatim.
- [ ] Add an automated translation-catalog check in `ui/tools/` (running in
  `make check-fast`) verifying built-in keys against shipped catalogs.

## 12.4 · Source access

- [ ] Allow the host to narrow global rights per source with fail-closed
  callbacks (`Authorize func(*web.Request) error` on `HealthSource`,
  `QueueTarget`, `QueueSnapshotSource` and `ExternalQueueAdapter`, plus
  optional `AuthorizeJobs` and `AuthorizeRetry` where applicable). Enforce
  access before reading, counting, linking, rendering or mutating across
  Health, dashboard widgets, Queues, job inspection, retry and direct URLs.
  Preserve existing behavior when no extra restriction is provided.

## Test allocation

- **Go unit**: per-source denial, revocation and zero callback invocations on
  deny across Health, widgets, Queues and external retry; structured
  `SummaryKey`/`SummaryParams` output and verbatim custom text.
- **Shared TS unit (`ui/tools/*.test.ts`)**: `priority`, `minWidth`,
  `narrowBreakpoint` (`639`/`640`/`'fit'`), `GridLayout` precedence, hidden
  payload exclusion, Adaptive/Table storage fallback and `i18n` catalog audit.
- **Playwright (extend existing paired specs)**: extend `monitoring.spec.js`
  and `grid-layout.spec.js` for actual header wrapping, sticky/overlap
  geometry at 320/639/640/1280 px, action reachability and denied-source
  invisibility on both clients.
