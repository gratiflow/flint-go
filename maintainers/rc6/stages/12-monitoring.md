# 12 · Readable tables and authorized monitoring

## 12.1 · Queue and monitor tables

- [ ] Choose layout by container width. For narrow action tables pair each
  visible value with its translated header and place actions after the data.
  Offer Adaptive and Table modes, remember the operator's choice per panel
  in this browser and tolerate unavailable storage. Keep wide screens stable.
- [ ] Keep complex rows with attempt history or multiple links accessible in
  a scrollable table. Avoid sticky overlap and duplicate focusable actions.
  Check long labels, empty actions, keyboard access and zoom.

## 12.2 · Standalone DataGrid

- [ ] Build on minimum widths, ordered summary fields, visible headers and
  saved layouts. Preserve explicit operator choices, sorting, selection,
  editing and standalone imports. Keep short headings legible. Never recover
  a hidden value from the row payload when composing compact details.
- [ ] Check fit and priority across constrained containers, including 639/640
  pixels. Test rules once in TypeScript. Reuse paired layout probes for
  actual wrapping, access to actions and geometry at mobile and desktop sizes.

## 12.3 · Built-in translations

- [ ] Cover the 21 catalog gaps found across Health, roles, member assignment,
  media and PDF previews, tags, sign-out and key issuance. Keep private guest
  translations on their existing server path. Preserve application overrides.
- [ ] Localize queue counts, wait ages, unavailable metrics, timeouts and
  built-in errors with structured parameters. Test both page and widget and
  preserve user-supplied descriptions verbatim. Check missing keys automatically.

## 12.4 · Source access

- [ ] Allow the host to narrow global rights per source for summaries, job
  inspection and retry. Enforce access before reading, counting, linking,
  rendering or mutating. Protect Health, widgets and direct URLs. Preserve
  existing behavior when no extra restriction is provided.
- [ ] Test independently denied operations, revocation and callback counts
  with Go tests. Check administrative and operational audiences. Use the same
  expected visible values and action counts for both clients.
