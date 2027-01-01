# 16 · Assemble operator work pages

> **16.1** is consolidated into
> [Stage 13.3](13-routing-sdk.md#133--resilient-independent-read-controllers-consolidated-from-161)
> so read and write controllers share one transport classifier.

- [x] **16.2** Compose a list with a `Drawer`, `Tabs`, relationships, files
  and permitted actions using public SDK imports. Preserve filters, location,
  focus and scroll. A deep link into a queue attempt or record must recheck
  access on the server and can never execute a command simply by being opened.
- [x] **16.3** Fix missing `'table'` in `Widget['kind']`
  (`ui/src/shared/dashboard.ts`) and add optional additive `Tone` on
  `dashboard.WidgetItem` where needed alongside `dashboard.Table`. Build a
  reusable needs-attention composition using existing widgets, `CountFrom` and
  `ResourceLink` (no dedicated core module). Display severity, count, age and
  an authorized destination for failed deliveries and unconfirmed operations,
  keeping thresholds and diagnosis in the host.
- [x] **16.4** Export read-only-capable `HistoryPanel` and `createHistory` in
  both React and Vue SDKs (reactively reloading and aborting stale fetches
  when `url` changes, with optional `onRefresh`). Compose record timelines
  using `History` + `ExternalSource` and custom pages, verifying scope, masks,
  pagination, worker and user events, and no restoration from partial events.
- [x] **16.5** Fix `ui/src/vue/useTusUpload.ts` to accept reactive options
  (`MaybeRefOrGetter<UseTusUploadOptions>` for full React parity) and isolate
  TUS `urlStorage` fingerprints in `tusController.ts` by panel/session scope
  with cleanup on user or session switch. Compare two independent upload
  workflows using `useTusUpload` and `onSession` (multiple files, pause,
  verified resume, expiry, ownership change, transfer vs processing status and
  uncertain completion). Never publish a private resume URL and avoid a second
  upload transport or mandatory core file manager.

For 16.2–16.5, deliver runnable compositions first and record whether a
repeated gap justifies a small public helper.

## Test allocation

- **Go unit**: `dashboard.WidgetItem.Tone`, `CountFrom` + `ResourceLink`
  authorization, `History` + `ExternalSource` scope/masks/pagination/partial
  event guard.
- **Shared TS unit (`ui/tools/*.test.ts`)**: `dashboard.test.ts` (`'table'`
  kind), `history.test.ts` (reactive `url` switch aborts prior request,
  read-only mode), `tusSession.test.ts` / `tusResume.test.ts` (Vue reactive
  options, session-scoped fingerprint, user-switch cleanup, 2 upload flows,
  processing vs transfer, uncertain completion).
- **Playwright (extend existing paired specs)**: extend `history.spec.js` and
  `custom-pages.spec.js` for Drawer + Tabs + `HistoryPanel` focus/scroll
  preservation, safe deep links and authorized Needs-Attention navigation.

## Acceptance evidence

- The [packaged pages](../../../examples/starter/web/testdata/consumer/pages/README.md)
  reuse public components and links. `reviewQueue.test.ts` checks selection and
  stale replies. `custom-pages.spec.js` covers real keyboard focus, scroll,
  navigation and team access without registering CRUD.
- `internal/modules/dashboard/widgets_internal_test.go`, `dashboard.test.ts` and the
  consumer's `attention_test.go` cover tone, thresholds and destinations.
  [Compiled SDK examples](../../../testdata/docs/ui/dashboard.ts) check the
  full `DashboardWidget` and preserve existing exhaustive `Widget` switches.
  The two filtered queues use `action-forms.spec.js` because that host has
  resources, separate grants and a real dashboard.
- `internal/history/external_projection_test.go` and `history.test.ts` cover
  source projection and request lifetimes. `history.spec.js` exercises the
  built-in timeline. `action-forms.spec.js` checks authorized ticket and order
  histories and access withdrawal. The public gallery uses a local loader.
- `tusSession.test.ts` and `tusResume.test.ts` check owner changes, late
  callbacks and recovery decisions. `module-composition.spec.js` runs the two
  training uploads. [Starter video](../../../examples/starter/VIDEO.md#verify)
  tests exercise a committed offset across reload, account isolation and a
  fresh transfer after signing back in. The old tab must also clear the DOM
  file selection. The same login lifetime covers an early pause, pending
  receipts, processing retries and staged gallery previews. A relative
  upload endpoint stays bound to its starting page. An in-flight save
  checks the login again before applying a reply, updating an owning
  form or navigating, even when the storage event has yet to arrive.
