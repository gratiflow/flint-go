# 16 · Assemble operator work pages

> **16.1** is consolidated into
> [Stage 13.3](13-routing-sdk.md#133--resilient-independent-read-controllers-consolidated-from-161)
> so read and write controllers share one transport classifier.

- [ ] **16.2** Compose a list with a `Drawer`, `Tabs`, relationships, files
  and permitted actions using public SDK imports. Preserve filters, location,
  focus and scroll. A deep link into a queue attempt or record must recheck
  access on the server and can never execute a command simply by being opened.
- [ ] **16.3** Fix missing `'table'` in `Widget['kind']`
  (`ui/src/shared/dashboard.ts`) and add optional additive `Tone` on
  `dashboard.WidgetItem` where needed alongside `dashboard.Table`. Build a
  reusable needs-attention composition using existing widgets, `CountFrom` and
  `ResourceLink` (no dedicated core module). Display severity, count, age and
  an authorized destination for failed deliveries and unconfirmed operations,
  keeping thresholds and diagnosis in the host.
- [ ] **16.4** Export read-only-capable `HistoryPanel` and `createHistory` in
  both React and Vue SDKs (reactively reloading and aborting stale fetches
  when `url` changes, with optional `onRefresh`). Compose record timelines
  using `History` + `ExternalSource` and custom pages, verifying scope, masks,
  pagination, worker and user events, and no restoration from partial events.
- [ ] **16.5** Fix `ui/src/vue/useTusUpload.ts` to accept reactive options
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
