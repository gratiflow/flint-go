# Client SDK

Prebuilt React and Vue clients are available via
`github.com/gratiflow/flint-go-assets/{react,vue}`. Use a custom client when
you need your own Inertia pages, field components, widgets or slots.
The host builds the selected SDK with its own extension code.
Try the [component gallery](ui-components.md) to copy a working example.

For a form or table in an existing application, [install the standalone
components](ui-components.md#prepare-the-client). They require only React or
Vue and the ability to import CSS.

## Pick an entry point

In the documentation search, include the client name to find its export.
Try `React Button` or `Vue DataGrid`. If two entry points export the same
name, include the subpath. For example, `Vue form.FormField` finds the
field type for a standalone form.

| Entry | React | Vue | Purpose |
| --- | --- | --- | --- |
| Package root | [flint-react](../reference/sdk/react.md) | [flint-vue](../reference/sdk/vue.md) | Panel components, hooks or composables, requests and notifications |
| `/controllers` | [createWriteState](../reference/sdk/react.md#controllerscreatewritestate) | [createWriteState](../reference/sdk/vue.md#controllerscreatewritestate) | Framework-free controller factories, write-engine primitives and pure helpers |
| `/form` | [Form](../reference/sdk/react.md#formform) | [Form](../reference/sdk/vue.md#formform) | Controlled fields and submission events |
| `/datagrid` | [DataGrid](../reference/sdk/react.md#datagriddatagrid) | [DataGrid](../reference/sdk/vue.md#datagriddatagrid) | Table, selection controls supplied by the caller and layout |
| `/build` | [flintBuild](../reference/sdk/react.md#buildflintbuild) | [flintBuild](../reference/sdk/vue.md#buildflintbuild) | Vite setup, capabilities and extension metadata |

Use `useCommandEditor` from the root or `createCommandEditorState` from
`/controllers` to [check a command after a lost response](actions-and-data.md#unknown-results-and-retries).
The host's `lookup` receives a `CommandAttemptRef` and an abort signal
and reports a `CommandLookupStatus` without repeating the command.

The complete package names are `@gratiflow/flint-react` and
`@gratiflow/flint-vue`. Both packages publish compiled ESM modules, CSS
and `.d.ts` declarations to npm with SemVer peer ranges (`vite: ^8.0.0`,
`react: ^18.2.0 || ^19.0.0`, `vue: ^3.5.0`). For applications that need no
custom frontend code, import the prebuilt embedded bundle from
`github.com/gratiflow/flint-go-assets/react` or `github.com/gratiflow/flint-go-assets/vue`
and pass `.FS()` to `flint.Config.ClientFS`.

### One-time secrets

Both SDKs export [`OneTimeSecret` and `useOneTimeSecret`](custom-pages.md#show-a-secret-once)
from the root and `createOneTimeSecret` from `./controllers`. Choose
`kind?: 'api' | 'mcp' | 'service'` or customize `title`, `hint`, `copyLabel`,
`copiedLabel`, `fallbackLabel`, `closeLabel`, `revealLabel`, `hideLabel` and
`expiredMessage`. Copy reports success or a manual fallback. Use
`concealable` with `defaultConcealed` to keep plaintext out of DOM text
and attributes while hidden, `expiresInMs` for timed cleanup and
`focusReturn` to restore focus after the trigger renders again.

Pass a single-use `begin()` ticket to `reveal(token, ticket)`. The monotonic
`generation` rejects late replies. Cleanup runs immediately on close,
`navigate`, `popstate`, `pagehide` or when Flint dispatches
`new CustomEvent('flint:history-change')`. A change of `scope`, `target`
or `owner`, `authorized: false` or detection of a rotated session binding
also clears the secret. The state's `toJSON()` omits the token.
Keep plaintext out of drafts, page props, snapshots, storage, history
and diagnostics.

## Prepare and build

Use Node 24 in the host's Go module. With Flint `v1.0.0-rc.6`, the generated
`package.json` pins `@gratiflow/flint-react` or `@gratiflow/flint-vue` to
`1.0.0-rc.6`. If npm reports `ETARGET` with stale metadata, retry
`npm install --prefer-online` in the generated directory.

For React, run the following.

```sh
go run . flint:prepare-ui
cd flint-ui/react
npm install
npm run dev      # local Vite HMR when APP_ENV=local and Config.Vite is set
npm run build    # production dist/ with SHA-256 flint-manifest.json
```

For Vue, run the standalone scaffold or pass `--client=vue` to `flint:install`:

```sh
go run github.com/gratiflow/flint-go/cmd/flint prepare-ui --client=vue
cd flint-ui/vue
npm install
npm run dev      # local Vite HMR when APP_ENV=local and Config.Vite is set
npm run build    # production dist/ with SHA-256 flint-manifest.json
```

The generated `vite.config.ts` enables auto-discovery for `pagesDir: './pages'`,
`fieldsDir: './fields'` (`app.field.<kebab>`), `cellsDir: './cells'`
(`app.cell.<kebab>`), and `widgetsDir: './widgets'` (`app.widget.<kebab>`).
During `npm run dev`, `flintBuild` writes a Vite `hot` file and watches those
directories so new pages, fields, cells and widgets reload without rebuilding
`dist/`. Outside `APP_ENV=local` (or without an active `hot` file), Flint
strictly verifies `dist/flint-manifest.json` and every asset hash.

In the host, set `cfg.Client` to `flint.React` or `flint.Vue` and supply a
filesystem rooted at the **contents** of the matching `dist` directory (from
the host root with the Go `os` package imported):

```go
cfg.Client = flint.React
cfg.ClientFS = os.DirFS("flint-ui/react/dist")
```

In production embed or deploy the `dist` directory with the server, including
`flint-manifest.json` and every hashed asset.

## Coexisting with Tailwind CSS v4

Flint declares its CSS cascade layers in the following order at the top of
`style.css` and standalone component stylesheets:

```css
@layer theme, base, datagrid, flint.tokens, flint.base, flint.layout, flint.components, flint.utilities, components, utilities;
```

Tailwind CSS v4's `@layer theme` and `@layer base` (Preflight) sit below
`flint.components`, so Preflight does not reset Flint buttons, borders or
inputs. Tailwind's `@layer components` and `@layer utilities` sit above
`flint.components`, so utility classes work directly on custom pages and
component overrides without `!important`. Unlayered host styles take
precedence, and `flintBuild` splits pages and heavy editors such as
`richtext-tiptap` and `tus-upload` into lazy chunks.

## Choose how to extend the UI

| Goal | Host responsibility | Client API |
| --- | --- | --- |
| Add a work page | Register the component name, props and policy | [Page discovery and layouts](custom-pages.md) |
| Show a list and form in your own app | Fetch authorized rows and handle submission | [Runnable Form and DataGrid example](ui-components.md) |
| Save only one part of a draft | Select writable fields, policy and conflict checks | [Section editor](resource-forms.md#independent-drafts-on-a-custom-page) |
| Confirm a command | Authorize the operation again on receipt | [Command editor](actions-and-data.md) |
| Pick related records | Scope initial labels and search | [ChoicePicker](relations.md#use-the-picker-on-a-custom-page) or [TreePicker](relations.md) |
| Display a custom metric | Check the viewer and load typed data | [Widget registration](modules-and-slots.md#generate-a-page-or-dashboard-widget) |
| Replace a header control | Pass only public authorized props | [Slots](modules-and-slots.md#share-a-header-control) |

Keep shared business rules and permission checks in Go. Use the
[panel request helpers](custom-pages.md#connect-actions-to-the-shell)
for protected interactions. Call `notify` for temporary feedback, and
use the [inbox](background-operations.md) for events that need durable history.

## Add a tool to a text field

Keep the native input, validation, history and export behavior. Mark each
readable, writable `Text` or `Textarea` on a resource form or single-record
`FormAction`. A reused field needs a separate opt-in for the action.

```go
description := fields.Textarea("description", "Description",
    fields.Editable(), fields.TextTool("dictation"),
)
comment := fields.ForAction(description, fields.TextTool("dictation"))
```

Use a short identifier matching `^[a-z][a-z0-9-]{0,63}$`. Register the
component in `FlintExtension.slots` as `flint.text-tool.<id>`. A missing slot
or older client leaves the input usable. Passwords, uploads, slugs, choice
fields and custom editors cannot host a tool. Bulk, guest, repeater and
standalone forms do not render these slots.

The SDK exports `TextToolProps` with `label`, `locale` and `begin()`. Call
`begin()` on a user gesture. It returns `null` if unavailable. Otherwise,
stop work on `signal.abort`, call `cancel()` to discard, and call
`insert(text)` only after review. It replaces the original selection or
appends if the field has not had focus. A result of `empty` or `limit`
allows correction. Discard `stale` results. After `applied`, saving still
requires the usual form submission. Only install trusted extensions.

If the server reports a read-only field, the resource editor keeps the
draft and hides the tool for that field. If the server can no longer name
the field, the editor hides all text tools until the form is reopened.

### Enable on-device dictation

Install the optional dictation adapter in your custom React or Vue panel.
For RC.6, pin the SDK and the adapter to `1.0.0-rc.6`.
The prebuilt clients do not include dictation.

```sh
npm install --save-exact @gratiflow/flint-speech@1.0.0-rc.6
```

[Register the slot](../ui/speech/README.md#register-the-slot).
For Vue, use `/vue`, `@gratiflow/flint-vue/build` and `flintBuild('vue', …)`.
Keep existing discovery options and extensions in your configuration.

```ts
// Dictation.ts
import { createDictation } from '@gratiflow/flint-speech/react'

export default createDictation({
  baseURL: '/static/speech',
  cachePrefix: 'office-speech:',
  languages: ['en', 'ru', 'uk'],
})
```

```ts
// vite.config.ts
import { fileURLToPath } from 'node:url'
import { flintBuild } from '@gratiflow/flint-react/build'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

const component = fileURLToPath(new URL('./Dictation.ts', import.meta.url))
export default flintBuild('react', {
  extensions: [speechExtension(component)],
}).then(withSpeech)
```

Run `npx --no-install gratiflow-speech-prepare ./static/speech` with the
installed Speech dependency. Serve the prepared files and license notices at
`/static/speech`, independently of the panel prefix. Serve `.gz` assets as
files without applying HTTP gzip encoding. Use a unique cache prefix per
application and a secure origin for microphone access. Rebuild the client.
`withSpeech` keeps the engine out of the initial vendor bundle. TinyASR
downloads about 36 MB after explicit confirmation. Starting capture requires
a separate click. Audio and preview stay on the device. Confirmed text
follows normal form validation and may trigger dependency requests.

## Translate client extensions

Import `registerMessages` from the package root. Vue uses
`@gratiflow/flint-vue` with the same arguments.

```ts
import { registerMessages } from '@gratiflow/flint-react'

registerMessages('ru', { 'Review queue': 'Очередь проверки' })
```

For a given language, registrations at startup are applied before the
server dictionary. An explicit registration after startup can override
a shared message. A component's own labels still take priority. Switching
language replaces the server dictionary for that language and revision,
including an empty dictionary. SDK registrations remain available.

For [server labels and guest forms](fields-and-files.md#translate-interface-labels),
use the Go configuration or Laravel catalogs. Only known client keys are
projected from Laravel. Rebuild custom clients to pick up live switching
of widget titles and filter choices. Existing clients can still use their
original scalar labels.

## Compose a resource list

For ordinary CRUD, register the Go model, fields and policy. The prebuilt client
already renders the list. To move the search box or use cards for one resource,
build a client with a [resource index override](custom-pages.md#replace-one-resource-list).
Import the following exports from the root of `@gratiflow/flint-react` or
`@gratiflow/flint-vue`.

| Placement | Components |
| --- | --- |
| Page and header | `ResourceListPage`, `ListHeaderActions` |
| Search and filters | `ListSearch`, `ListFilters` |
| Saved views, columns, refresh, import and export | `ListViews`, `ListTools` |
| Selected records | `ListBulkActions` |
| Results and navigation | `ListResults`, `ListTable`, `ListPagination` |
| Individual cards | `ListRowSelect`, `ListCell`, `ListRowActions` |

`ResourceListProps` carries a top-level `resource`. Keep using `PageProps<T>`
for custom pages with `data`. Render one `ResourceListPage` per page. Its
descendants share one `useResourceList()` controller. Calling the hook again
does not fetch data. Read the current snapshot in React and access properties
on the reactive controller in Vue.

Read `rows`, `visibleFields`, `query`, `pager`, `views`, `selection`, `busy`,
`needsRefresh` and `error`. Call `search(term)`, `applyFilters(values)`,
`clearFilters()`, `sortBy(key)`, `open(row)` or `refresh()`. Keep a local draft
until the server returns the applied query. A filter object replaces non-search
conditions by public key. Use a string array for multiple choices and
`{ from: 0, to: 100 }` for a range. Omit a key to remove it. Explicit `false`
and an exact empty string on a filterable text field are real conditions.

Disable local layout switches while `editingCell` is true. Replacing a table
with cards unmounts the active editor without triggering a navigation guard.

Use `rowActions(row)`, `bulkActions` or `collectionActions` for custom buttons.
Named actions keep their Go key. Built-ins use a separate prefix, for example
`builtin:view`, `builtin:edit`, `builtin:batchEdit` and `builtin:update:approve` for the
bulk update named `approve`. Find a command by `key`, show its translated
`label`, respect `disabled`
and `reason`, and call `run()` from the button. A navigation command can
provide an `href`. Read commands again after a selection or page change.
For a custom edit button, use `command.run(event.currentTarget)` to respect
the resource's page, modal or drawer setting. Give the button a stable HTML
`id` based on the row ID. When a modal or drawer closes, Flint restores
focus to that button if it is still visible and enabled in the list.
Flint handles confirmation, plans, revision conflicts and refresh. If a
confirmed write cannot refresh the page, retry the read only.

## Extend a widget page

Start with the [Go order desk](custom-pages.md). To link its queues, supply
a custom `Component` and render `WidgetPage` with the original page props.
Import it and the types below from `@gratiflow/flint-react` or
`@gratiflow/flint-vue`. No client callback is needed for independent lists.

```ts
const overrides = { processing: ProcessingCards }

function afterCommit(event: WidgetCommit, page: WidgetPageController) {
  if (event.widgetKey === 'confirmed') return page.refresh('processing')
}
```

In React pass `onCommitted={afterCommit}` and
`overrides={overrides}`. In Vue pass
`:on-committed="afterCommit"` and `:overrides="overrides"`.
The override receives the nearest list context. Compose `ListSearch`,
`ListResults`, `ListCell` and `ListPagination` with `useResourceList()`.
The embedded `ResourceList` owns the controller and renders without a second
shell. See the executable [React](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.tsx)
and [Vue](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.vue) examples.

The callback receives the widget and action keys once per confirmed change.
For a custom effect, set `Committed: true` only after a successful change.
Previews, queue submissions, no-ops and failed or uncertain writes do not
count. A failed refresh can be retried without repeating the command.
`useWidgetPage().refresh(key)` addresses the current page. An unknown key
rejects the promise. While the document is hidden or the widget is being
edited, refreshes wait for one read when the page is visible and editing
has ended. A reload after a write can satisfy those refreshes.

## Style custom pages and reuse primitives

Use `--flint-*` variables for the current theme. Both `@gratiflow/flint-react` and `@gratiflow/flint-vue` (and their
standalone `@gratiflow/flint-{react,vue}-components/ui` entry points) export
`RowActions` and `RowActionsProps` alongside layout primitives (`Columns`,
`Stack`, `DescriptionList`), rich form editors (`FieldRenderer`,
`MarkdownEditor`, `CodeEditor`, `ColorField`, `TagsField`, `KeyValueField`,
`JSONRepeaterField`), media and resumable upload primitives (`MediaPreview` for
image/audio/video/PDF previews with error retry and `useTusUpload` for custom
TUS upload screens with progress, pause, resume and cancellation), and Top-Layer
overlays (`Popover`, `DropdownMenu`).
Open the [component gallery](ui-components.md) for interactive controls,
example markup and keyboard behavior. A custom sidebar receives
`sidebarCollapsed` in its slot props; keep an accessible name on each
destination when the sidebar only shows icons.

### Show panel counts in a widget or slot

Import `useNotificationSummary` and `useOperationSummary` from the React or
Vue package root. Call them in a child of `Shell`, including a replacement
for either built-in indicator. Each module shares one polling cycle across
its mounted consumers. Reading the inbox count does not load the feed.

```tsx
import { useNotificationSummary } from '@gratiflow/flint-react'

export function InboxLink() {
  const inbox = useNotificationSummary()
  return inbox && <a href={inbox.url}>Inbox · {inbox.unread} unread</a>
}
```

```vue
<script setup lang="ts">
import { useOperationSummary } from '@gratiflow/flint-vue'
const jobs = useOperationSummary()
</script>

<template>
  <a v-if="jobs" :href="jobs.url">Jobs · {{ jobs.active }} active · {{ jobs.unread }} unread</a>
</template>
```

Both clients return read-only counts and the panel link. Vue wraps the value
in a computed ref, so use `.value` in script. A zero count is valid. The value
is `null` outside the shell, when the module is unavailable or after access
is denied. Keep your layout and click handling in the component. Use
`refreshNotificationCenter()` to refresh the count after an application event.
If either module receives HTTP 401, both summaries stay `null` until a full
page reload. Going back in browser history cannot restore the old counts.

### Review a record without leaving the list

In the [moderation example](../examples/starter/web/testdata/consumer/pages/README.md),
**Preview** opens a `Drawer` with `Tabs` for the text, author and attachments.
Escape returns focus to the row without changing the filter, location or scroll.
When approval removes the row from the filtered list, `focusFallback` returns
focus to the filter. The host rechecks team membership for the detail page,
download and approval. Visiting the record never submits the approval.

To add a timeline, import `HistoryPanel` from the package root and pass the
authorized row's `historyUrl` as `url`. Omit `onRefresh` for a read-only panel.
It can compare available versions but cannot preview or submit a restoration.
Supply `onRefresh` to re-read the parent record after a restoration attempt.
The server still controls access and which complete snapshots can be restored.
Switching `url` clears the previous record and retires outstanding requests.
It cannot undo a write already received by the server.

The ticket desk uses [external intake events](../examples/starter/web/testdata/consumer/ticket_history.go)
and the order desk reads Flint history. For a custom view, import
`createHistory` from `/controllers`, subscribe to changes and call
`sync({ url, onRefresh })` on mount and whenever the target or access changes.
Unsubscribe on unmount. An optional `load(url, cursor, signal)` replaces the
timeline read only. Keep the loader stable across renders.

### Attach a resumable upload to a draft

Pass `onSession` to `useTusUpload` with either a custom `endpoint` or a Flint
`client`. Give each draft attachment a stable, distinct `target`. The app
decides where to save the association and verifies ownership on the server.

```ts
const upload = useTusUpload({
  endpoint: draft.uploadEndpoint,
  target: draft.attachmentKey,
  onSession: ({ target, uploadUrl, kind }) => saveDraftUpload(target, uploadUrl, kind),
  onComplete: receipt => finishAttachment(receipt),
})
```

Flint reports a validated same-origin URL under the endpoint after a successful
POST (`created`) or HEAD (`resumed`). An expired upload that falls back to a
new session reports only the new URL. Retries report each URL once per run.
An explicit resume can report it again and keeps the original target. Make
`saveDraftUpload` idempotent and handle its errors in the app. The transfer
continues without waiting for the handler. Use `onComplete` for the final
result. Treat the upload URL as private. Keep it out of rendered markup,
Inertia props and logs. Forward the optional second argument of `onSession`
to your request as its abort signal.

Use one controller per file. Vue accepts an options object, a ref or a getter.
Each start takes the current options. Pause and resume retain the original
draft. The [training desk](../examples/starter/web/testdata/consumer/trainingSchedule.ts)
uploads a handout alongside a recording. The recording needs a separate
processing check after transfer. If a response is lost, check the draft
before submitting another attachment.

The browser can resume an unchanged file across reloads in the same panel and
login. A different login retires the saved association, even for the same
account. With host sign-in, supply a stable, opaque `ownerScope` for the
account and rotate the CSRF token on sign-in. Without a verified storage
scope or access to browser storage, only the current run can resume in memory.
Older unscoped entries cannot prove ownership and are ignored.

When a different login is detected in another tab, the old form clears its
resumable file selections, pending receipts and processing controls. The
gallery drops local previews and staged files. Text edits stay in the form.
Reopen the record under the current login before choosing files again.
When saving a receipt tied to a login, the form uses JSON so it can check
the login again before applying the response or following a redirect. If
the login changed during the save, check the record before trying again.

When checking a saved URL with HEAD, Flint treats only HTTP 404 and 410 as
an expired session. A temporary failure such as 429 or 503 retries the same
URL. A 401 or 403 stops the transfer. A later attempt can reuse a saved URL
only while its panel, owner and login still match.

For a custom endpoint, return the file size in `Upload-Length` and the number
of bytes already stored in `Upload-Offset` on HEAD. Flint checks both values
before reporting a resumed session. Each successful PATCH must return
`204 No Content` with `Upload-Offset` equal to the previous offset plus the
number of bytes in that chunk. If the acknowledgement is invalid, Flint
stops the upload and skips `onComplete`.

### Customize a resource record preview

Register a slot named `flint.resource.<resource key>.detail` in the same
client build. For example, `flint.resource.categories.detail` replaces the
content of the Categories **View** dialog. Flint retains its header,
close controls and focus behavior; without a slot the regular field list shows.

The React or Vue component receives `RecordDetailProps`: the row's `id`
and its readable, display-ready `values`. Use your own component markup
for layout, links, or structured content. Stored values are data, not HTML;
do not render them as raw markup. The slot does not fetch additional data
or grant access to hidden fields.

### Action feedback

Flint's Go handlers own the type, title, and localized text of built-in operation notifications. An explicit Refresh delivers its notification with the updated Inertia list. With server-side sessions, the resource editor normally uses Inertia redirects and one-time flash data, with field errors on the form page. The editor uses the JSON action contract for login-bound upload receipts, cookie sessions and requests without session middleware. Table deletion and project appearance saves deliver their operation notifications in JSON. Hosts with custom client bundles should rebuild with the current SDK to receive server-driven notifications.

React and Vue render the same payload, including through a custom notification provider. A failure to reach the server uses a catalog supplied as an Inertia once prop. The panel loads a fresh catalog when the locale revision changes and uses it across visits. A confirmed deletion followed by a failed reload keeps its confirmed status and prompts the user to refresh. Diagnostics retain their separate permission checks.

Flint compares decoded model fields and normalized appearance settings after applying authorization and revision checks. A valid request with the current values succeeds quietly and keeps the existing revision.

Successful changes to the personal color mode or interface language are reflected directly in the panel. The panel shows a notification if saving or applying the preference fails.

Both SDKs export `confirmAction({ title, confirmLabel, danger })` and
`notify({ type, title?, message, action? })` for custom components. Await
confirmation before performing a destructive action. Notification types are
`success`, `info`, `warning`, and `error`. Pass `action: { label: 'Undo', onSelect }`
for inline **Toast Undo** actions inside the toast card (also supported inside
modal dialogs via `feedbackWithin`).

The built-in confirmation and notification providers are enabled by default. Custom apps can replace either one with `mountFlint({ feedback: { confirm, notify } })`. A custom confirmation provider receives an `AbortSignal` so it can close its dialog on navigation. Set either provider to `false` to disable it. Disabled confirmation declines the action, and validation remains visible in the form when cards are disabled.

In React and Vue, custom `notify` providers can key queued notices by
`notification.operationId`. Pass an optional `feedback.dismissOperation(id)`
to remove the matching notice when a result arrives, My operations displays
the job, or Flint clears notices. Ignore IDs that have already timed out.

## panelFetch

Import `panelFetch` from `@gratiflow/flint-react` or `@gratiflow/flint-vue`.
Use a URL supplied by the server, including its mount and query string.
The current panel document must enable the operation. [Connect application
routes](routing.md#connect-application-routes-to-panelfetch) in Laravel Go.

```ts
async function download(url: string, signal: AbortSignal) {
  const response = await panelFetch(url, { signal, cache: 'no-store' })
  if (!response.ok) throw new Error(await response.text())
  if (response.status === 204) return
  const name = response.headers.get('Content-Disposition')
  return { name, file: await response.blob() }
}
```

`PanelFetchOptions` accepts `method`, `headers`, `body`, `cache`, `signal` and
`retryOnCsrf`. Supply a Fetch body such as a Blob, FormData, URLSearchParams,
byte array or a stream supported by the browser. Let the browser set the
multipart boundary. For JSON, stringify the body and set its content type.
The SDK sets credentials and CSRF headers and refuses redirects.

HTTP errors return a readable `Response`. Check the status before consuming
the body once. For incremental results, read `response.body?.getReader()`
and cancel the reader when done. An invalid target, abort or network failure
rejects the promise. A lost response leaves the write outcome unknown.

`panelFetch` returns `Promise<Response>`. Import `isPanelFetchError`,
`PanelFetchError` and the type `PanelFetchErrorCode` from the same package
root. Only a `PanelFetchError` (`extends TypeError`, `dispatched: false`)
identifies an SDK refusal before `fetch`. A network failure can also throw
a `TypeError`, even after the server has committed the write.

```ts
async function archive(url: string) {
  try {
    return await panelFetch(url, { method: 'POST' })
  } catch (error) {
    if (!isPanelFetchError(error)) throw error
    const code: PanelFetchErrorCode = error.code
    return { dispatched: error.dispatched, code }
  }
}
```

Use `code` to identify the refusal. The codes are
`missing_document`, `invalid_policy`, `invalid_target`, `route_not_enabled`,
`conflicting_scope`, `invalid_method`, `method_override_forbidden` and
`invalid_headers`. `panelRequest` also uses `invalid_precognition_method`
for live validation outside POST, PUT or PATCH.

The default sends once. A marked 419 confirming rejection before dispatch in
the same panel session refreshes the token for the next call. Opt into
`retryOnCsrf: true` to repeat once with a reusable body. A one-shot stream,
an abort, a changed page or session, an ordinary 419 and an application
response cannot trigger this retry. A confirmed change of the independent
session can take the operator to sign-in. Never infer that a command can be
repeated after losing its response.

Existing `panelRequest` and `usePanelRequest` calls retain JSON parsing and
their single confirmed CSRF retry. For compatibility, these helpers can
still receive an HTTP response for an unlisted URL inside the panel mount.
With independent login, unlisted URLs receive no cookies or panel tokens.
Conflicting route rules still block the request. Use `panelFetch` for new
application endpoints and [connect them explicitly](routing.md#connect-application-routes-to-panelfetch).
Collection commands still require the
[explicit retry rules](actions-and-data.md). When upgrading from RC.4,
rebuild the server and custom client together to use these features.

## Classify a request

Import `classifyRequestOutcome` and the type `RequestOutcomeKind` from
`@gratiflow/flint-react/controllers` or `@gratiflow/flint-vue/controllers`.
Call `classifyRequestOutcome({ response, signal })` on a reply or
`classifyRequestOutcome({ error, signal })` in the catch block. The function
leaves the body unread. You can also pass `{ status, headers, data }`.

| `kind` | Meaning |
| --- | --- |
| `ok` | HTTP 2xx. Verify any required confirmation in the body separately. |
| `local_refusal` | The SDK refused this attempt before dispatch. |
| `aborted` | The signal was aborted or the error was an `AbortError`. Cancellation takes precedence. |
| `validation` | HTTP 422 |
| `conflict` | HTTP 409 |
| `session_changed` | 401, 419, a 403 with `X-CSRF-Error: token-mismatch`, or a rejection with `X-Flint-CSRF-Recovery: session-changed` |
| `denied` | Ordinary 403 or 404 |
| `error` | Other 4xx responses |
| `unknown` | Network failure, opaque redirect, missing status, 5xx or another unconfirmed result |

If a write is `unknown`, check the record before repeating it. A local
refusal on an idempotent retry leaves the original phase `unknown` and
keeps any `PendingWrite` lock. The write engine reports the retry's
`outcome` as `local_refusal`. Command editors reuse the original body and
`requestId`. Collection commands never replay Apply automatically on 419.

## Refresh panel data

Use `usePanelRequest<T>()` once per independent read. In Vue the state
fields are refs. After `execute(url)`, inspect `outcome` and `lastSuccessAt`
(time of the last success in milliseconds since the Unix epoch by default).

- On a network failure or 5xx, `unavailable` is true. If a previous read
  succeeded, `data` retains that result and `stale` is also true. A 422
  exposes validation details in the returned result's `data` without
  replacing a previous success.
- A 401, 403, 404 or 419 clears the data and timestamp immediately. Call
  `setScope(recordKey)` or pass `{ scope: recordKey }` to the hook when
  switching records. A changed scope cancels old work and clears state.
  Changing the URL alone does not reset this hook.
- By default `empty` marks a successful `null`, `undefined`, empty string
  or empty array. Both `0` and `false` are values. Supply `isEmpty` to
  recognize an empty result in your own format.

For polling, call `execute(url, { background: true })`. Concurrent background
GETs with the same URL and signal share a request when they have no body
or precognition. While hidden or after `setEditing(true)`, only the latest
deferred refresh waits. It runs once the document is visible and editing
has ended (`setEditing(false)`). Writes never coalesce. `abort()` cancels
work and keeps the last result. `reset()` also clears it.

## Protect a draft

Import [`useDraftGuard(active, options)`](custom-pages.md#protect-an-editor-with-usedraftguard)
from the package root. React takes a boolean and `DraftGuardOptions`.
Vue accepts `MaybeRefOrGetter<boolean>` and `MaybeRefOrGetter<DraftGuardOptions>`
so the options can change while the guard stays active. Supply `revision`
to invalidate approval after an edit. Before closing a drawer locally,
check `await guard.requestLeave()` on the returned guard.

Declining a guarded Back or Forward keeps the draft and restores the
editor's URL. Without the Navigation API, Flint resumes from the saved
Inertia history position after a reload. If the position is missing or
unchanged, the host handles the traversal with shared login. An independent
session revalidates the page on the server, including when the browser
restores it from the back/forward cache.

## Check compatibility

Run `go run . flint:doctor --json` in the host once it starts. Check the
client, SDK fingerprint, manifest contract, capabilities and bundle version.
When an old client lacks an enabled page or required control, startup may
fail before the console can run. Update `@gratiflow/flint-{react,vue}`, [refresh the
lockfile](upgrading.md#refresh-an-existing-custom-client) and rebuild.
Never add a capability by editing the manifest.

Custom bundles use client contract 9 with additive boolean `capabilities`
flags (`actionEffects`, `tableSummaries`, `softDeleteModes`, `morphToSelect`,
`slugEditor`, `relationForms`, and more). Prepare the SDK and rebuild `dist`
whenever enabling a feature that requires a new capability. Form controls
follow the action URLs provided by the server.

A client source change in the Flint repository requires `make ui-build`.
The [React](../reference/sdk/react.md) and [Vue](../reference/sdk/vue.md)
indexes list the exported names, public types, pages, slots and enabled
capabilities for this checkout.
