# Build a panel from application pages

The [consumer](../custom_pages.go) keeps the starter's site and host login.
It replaces the panel module list with a sidebar, breadcrumbs, personal
notifications, background operations, menu badges and three application pages under `/office`.
No resource or grid registration is required.

- [Analytics](Analytics.tsx) ([Vue](Analytics.vue)) composes `PageHeader`,
  `Select`, `Tooltip`, `IconButton`, `Panel` and `Alert` from the public SDK.
  The application owns the chart. Its bars form a native radio group with one
  tab stop. Tap a bar or use the arrow keys to read the exact visit count.
  Changing the period calls a protected JSON endpoint and cancels any
  outstanding request. A failed refresh leaves the last report visible.
  The activity links use `useNotificationSummary()` and `useOperationSummary()`
  to share the header's counts and refresh requests.
- [Reviews](Reviews/Index.tsx) ([Vue](Reviews/Index.vue)) renders the
  application's own moderation table. The [host model and handlers](../reviews.go)
  restrict access by role and team. Publishing a review and creating its
  personal notification share one database transaction.
- [Review details](Reviews/Show.tsx) ([Vue](Reviews/Show.vue)) uses the
  server's authorized parent link. The inbox resolves record links against
  the current viewer's permissions.

To use the client examples with an installed Flint application, prepare the
React or Vue client. Copy `reports.ts`, `reports.css`, `Analytics` and the
`Reviews/Index` and `Reviews/Show` components into its `pages/` directory.
Put `InboxLink` and `OperationLink` beside the `pages/` directory.
Use `.tsx` for React or `.vue` for Vue and preserve `Reviews/`. Use the generated Vite configuration with
`pagesDir: './pages'`. Rebuild the client and serve its `dist` via
`Config.ClientFS`. Adapt the Go declarations and model to your own host.

Run `make test-consumer` at the repository root to exercise both packaged
SDKs. The [browser tests](../../../tests/custom-pages.spec.js) run these
pages with the original generated scaffold before the consumer adds any
custom fields, slots or explicitly registered pages.

The [module composition tests](../../../tests/module-composition.spec.js)
also register these links as the `flint.inbox` and `flint.operations`
slots and render a second copy in a dashboard widget. The training desk
uses `useTusUpload` to attach each confirmed upload session to the selected
draft. Playwright supplies the sample TUS and draft endpoints, including
a partial upload that resumes after a page reload.

## Resource actions on application pages

The [action example](../action_desks.go) keeps the starter's independent
administrator login and catalogue under `/panel`. It adds a Ticket model,
migration and seeder. Each page calls `Records().List` for the current query
and passes those IDs and revisions to `flint.DescribeAction`. The same
query goes to `flint.DescribeCollectionAction`. The SDK's
`CollectionActionButton` takes the resulting descriptor, the checked
records and a callback that reloads the same page.

- [TicketDesk](TicketDesk.tsx) ([Vue](TicketDesk.vue)) moves open tickets
  between queues. The action requires `tickets.move` and explains why
  closed tickets are skipped. With `tickets.archive`, operators can also
  [archive tickets](../ticket_archive.go) after checking a calculated count.
  A unique request ID protects the write and a receipt records its result.
- [OrderDesk](OrderDesk.tsx) ([Vue](OrderDesk.vue)) reuses the registered
  `demo-orders.cancel` action, including its conditional comment field.
  The manifest command downloads the checked orders in one CSV file.

Copy the two page components, `actionDesk.ts` and `actionDesk.css` into
`pages/`. Put [ActionDesk.tsx](../ActionDesk.tsx) or
[ActionDesk.vue](../ActionDesk.vue) beside the `pages/` directory. This
shared table passes either `recordId` or `selectedIds` to the SDK's
`RecordActionButton`. Its async `onRefresh` reloads the same filter, sort
and page, then returns the new action descriptor. If the read fails, the
callback throws so the button can offer to retry the read.

Run `make test-browser-action-forms` for the [SQLite browser tests](../../../tests/action-forms.spec.js)
on both packaged clients. The SQL target `make test-browser-action-forms-sql`
requires separate disposable PostgreSQL and MySQL databases per client.
