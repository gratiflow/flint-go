# 12 · Readable tables and authorized monitoring

## 12.1 · Queue and monitor tables

- [x] Fix mid-word header wrapping in `ui/src/shared/style.css` (keep `th` on
  `overflow-wrap: break-word; word-break: normal` while allowing `td` values
  to wrap) and remove unconditional sticky `[data-actions]` overlap on narrow
  viewports.
- [x] Choose layout by container width. For narrow action tables pair each
  visible value with its translated header and place actions after the data.
  Offer Adaptive and Table modes, remember the operator's choice per panel
  in this browser and tolerate unavailable storage. Keep wide screens stable.
- [x] Keep complex rows with attempt history or multiple links accessible in
  a scrollable table. Avoid sticky overlap and duplicate focusable actions.
  Check long labels, empty actions, keyboard access and zoom.

## 12.2 · Standalone DataGrid

- [x] Fix mid-word header wrapping in `ui/src/datagrid/grid.css` so `th`
  preserves whole short headings while `td` stays wrappable.
- [x] Keep a two-mode adaptive contract (scrollable Table and Compact card,
  never silently hiding columns inside Table mode). Add optional `priority`
  on `GridColumn` to order automatic `summaryFields` when `summaryFields` is
  omitted, and support opt-in container-fit switching (`narrowBreakpoint`,
  defaulting to `640` for compatibility, with `'fit'` comparing visible
  `minWidth` sum to container width).
- [x] Preserve explicit `summaryFields`, saved `GridLayout`, sorting,
  selection, editing, operator mode toggles and standalone imports. Never
  recover a policy-hidden value from the row payload when composing summary
  or expanded details.

## 12.3 · Built-in translations

- [x] Cover the 21+ catalog gaps found across Health, roles, member
  assignment, media and PDF previews, tags, sign-out and key issuance. Keep
  private guest translations on their existing server path. Preserve
  application overrides.
- [x] Replace hardcoded English formatting in `monitor` (`queue_health.go`,
  `external_queues.go` attempt-count notes, `health_module.go` page and
  dashboard widget readings, `queue_jobs.go`) with structured translation
  keys and parameters. Preserve user-supplied descriptions verbatim.
- [x] Add an automated translation-catalog check in `ui/tools/` (running in
  `make check-fast`) verifying built-in keys against shipped catalogs.

## 12.4 · Source access

- [x] Allow the host to narrow global rights per source with fail-closed
  callbacks. Check the source before reading, counting, linking, rendering
  or mutating across Health, dashboard widgets, Queues, job inspection,
  retry and direct URLs. Preserve current global rules by default.

## Implementation decisions

- Use the existing request context so checks also work in health sources
  and widgets. Health and snapshots take `Authorize(context.Context) error`.
  External queues and native queue policies take one additional
  `monitor.QueueAction` for summary, inspection or external retry. The
  typed action keeps these checks together. `QueueTarget.Policy` is a
  pointer so the target remains comparable. Registration copies the policy.
- Resolve named message parameters on the server for pages and widgets.
  This preserves the existing summary and detail fields and custom text
  without adding attributes to the client contract.
- The standalone grid keeps 640 pixels by default. In `fit` mode only
  visible data columns count, using saved widths before minimum widths.
  Selection controls and actions can still need horizontal scrolling.

## Test allocation

- Go units cover source denials, revocation, callback counts, translated
  messages and verbatim custom text. The existing HTTP tests also check
  the actual owner routes and database selection.
- Shared TypeScript units cover priority, minimum widths, breakpoints,
  saved layouts, hidden values, layout storage and the translation catalog.
- Extend existing paired scenarios for monitor geometry and actions,
  header wrapping, and grid navigation across real Inertia responses.
  The UX fixtures check translated labels, history and missing actions.
  The standalone browser test also exercises old component wrappers.
  Keep access decisions and proof that a denied source was never loaded in Go.
