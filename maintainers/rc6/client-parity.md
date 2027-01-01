# React and Vue acceptance

Start from one independent set of expected outcomes. Equal output from two
implementations can still be wrong.

- Put model transitions and transforms in shared TypeScript. Keep framework
  code focused on rendering, subscriptions, events and disposal.
- Use matching public exports, data shapes, capability requirements, defaults,
  labels, language overrides, actions and errors. Respect framework-native
  conventions for props, events and hooks.
- Accept reactive inputs (`MaybeRefOrGetter` or `Ref`) in Vue composables and
  components wherever React hooks or components respond to updated options or
  props across renders (for example `useTusUpload`, `useSectionEditor` and
  `HistoryPanel`), cancelling stale work when target identity changes.
- Keep Go and TypeScript descriptor contracts synchronized (for example
  `Widget['kind']` matching every server `panelweb.WidgetKind`) and check
  built-in translation keys automatically against shipped non-English catalogs
  in `make check-fast`.
- Unit-test the shared rules once. Type-check both clients and exercise their
  packaged entry points. Check a denied direct request on the Go boundary.
- Extend the existing paired browser fixture for actual visibility, accessible
  names, tab order, focus, history, overflow and composition. Assert visible
  values, destinations and action counts against the fixture, including the
  absence of unauthorized data. Avoid assertions on source substrings.
- Check wide and narrow containers, keyboard navigation, long localized text
  and an empty state where relevant. Keep raw custom messages intact.
  Use English screenshots in public PRs and keep Russian checks separate.

See [interface acceptance](../ux-review.md) and
[the browser profile rules](../../CONTRIBUTING.md#adding-tests).
