# 13 · Reuse handlers, classify requests and preserve reads

## 13.1 · Route and handler reuse

- [x] Exercise a standalone edit form and a grid row command under a nested
  panel mount against already registered Laravel Go routes using
  `panel.FetchRoutes()` first. Add an explicit named target API only if both
  cases still force duplicate route registration. Keep panel-relative
  defaults, preview, scope, CSRF and the distinction between site and
  independent sessions. Reject ambiguous bindings before dispatch and
  preserve the existing handler and validator.

## 13.2 · Typed pre-dispatch refusals and unified classification

- [x] Preserve the raw `Promise<Response>` from `panelFetch`. Throw a typed
  `PanelFetchError` (`extends TypeError`, `dispatched: false`, machine-readable
  `code`) for pre-dispatch refusals instead of untyped errors.
- [x] Provide one shared outcome classifier (`ok`, `local_refusal`, `aborted`,
  `validation`, `conflict`, `session_changed`, `denied`, `error`, `unknown`)
  and adopt it across `writeState`, `panelRequest`, `actionButton`,
  `collectionActionButton`, `widgetPage` and `monitor`. Preserve the tested
  same-session CSRF recovery rule. Ensure a local refusal on retry never
  clears a prior `unknown` state or releases `PendingWrite`.

## 13.3 · Resilient independent read controllers (consolidated from 16.1)

- [x] Fix `createPanelRequest` (do not overwrite last-known-good `data` with
  error bodies on transient `5xx`/network failures) and `createRelations`
  (do not wipe loaded relations on transient refresh failure). Always clear
  sensitive data immediately on `401/403/404/419` or scope change.
- [x] Extend `usePanelRequest` and `WidgetSource` to distinguish last success
  timestamp, `stale`, `unavailable`, `empty` and measured `0` separately,
  cancel obsolete loads and pause background refreshes while hidden
  (`document.visibilityState`) or editing.

## 13.4 · Public navigation and session guards

- [x] Build on the already exported `useDraftGuard` and `session-history.js`
  so draft cancellation, sensitive page revalidation and session changes work
  cleanly through public SDK imports in both frameworks. A declined navigation
  must keep both URL and draft.

## Implementation decisions

- `FetchRoutes` alone left both standalone renderers prefixing application
  paths. [`flint.FetchTo`](../../../docs/routing.md#target-named-application-routes-with-fetchto)
  requires exactly one matching route, even within a single scope. Bind the
  row command's method and path, suppress writes in preview and check the
  form or command's `fetchScope` against the document before dispatch.
- Keep `PanelFetchError` for local refusals. Export
  [`classifyRequestOutcome`](../../../docs/sdk.md#classify-a-request) from
  `./controllers` and retain the six existing `classifyWriteReply` results.
  Keep the original write claim across a refused retry. Same-session CSRF
  recovery never replays collection Apply.
- `usePanelRequest`, relations and `WidgetSource` preserve successful reads
  on transient failures and clear revoked data. Coalesce deferred background
  reads while hidden or editing. Only a fresh replacement read satisfies
  the widget's `afterCurrentRead()` check after a write.
- `useDraftGuard` tracks committed React options and watches Vue options
  synchronously. `session-history.js` resumes the saved Inertia position
  on cold load and restores the editor URL before asking. Leave unmarked
  or equal positions to the host unless a bound session needs revalidation.

## Test allocation

- **Go unit**: `FetchRoutes()` under nested mount, standalone form + grid
  command, ambiguous binding refusal, preview/CSRF/session isolation.
- **Shared TS unit (`ui/tools/*.test.ts`)**: fake transport and fake clocks
  covering pre-dispatch refusal (0 dispatches), cancellation before/after
  dispatch, network failure, redirects, 401/403/409/419/422/503, incomplete
  2xx, retry refusal preserving `unknown`, `keepPreviousData`/`stale`/`0` and
  `visibilityState` pause across `panelFetch`, `writeState`, `panelRequest`,
  `actionButton`, `widgetPage` and `relations`.
- **Playwright (extend existing paired specs)**: extend
  `record-navigation.spec.js` and `custom-pages.spec.js` for Back/Forward
  draft cancellation, cold history restoration, stale responses and host vs
  independent login.
