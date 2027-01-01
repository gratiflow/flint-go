# 15 · Preserve independent edits and protect secrets

- [x] Build on the already exported `useDraftGuard` and `SectionEditor` for
  ordinary settings and role forms. Add `changedFields`, `resetField(key)`
  and `reset()`, optional `isEqual`/`normalize` rules, and preserve edits made
  during an in-flight save.
- [x] Show the original, local and server values on revision conflict. Keep
  independent sections intact and clearly distinguish a committed save whose
  follow-up reload failed (`committed` + `reloadFailed`) from an unconfirmed
  write. Leave host-specific deployment/apply status (such as saved vs applied
  daemon config) to host composition with `Badge`/`Alert`/`DescriptionList`.
- [x] Export the existing `OneTimeSecret` component, `useOneTimeSecret`
  hook/composable and `createOneTimeSecret` controller in both SDKs. Support
  both built-in presets and custom copy, copy feedback, concealment, optional
  expiry timer and immediate cleanup on close, navigation, target or scope
  change, permission loss or user change. Guard with a monotonic generation
  so a late reply can never repopulate a retired secret, and keep secret
  values out of persisted drafts, page props, snapshots, diagnostics and
  history restoration.

## Acceptance evidence

- `ui/tools/sectionEditor.test.ts` and `ui/tools/writeState.test.ts` cover
  field resets, normalized changes, three-way conflicts and edits during
  save and reload. Reverting a field during a write keeps the leave guard
  active until the outcome is known. Vue tests change reactive comparison
  rules after typing and check the guard, save controls and outgoing values.
  After a confirmed write, retrying a failed read must preserve the draft
  and issue no second write.
- `ui/tools/oneTimeSecret.test.ts` covers expiry, concealment, redaction,
  cleanup on navigation and identity changes, and rejection of late replies.
- `ui/tools/gallery-guide.test.ts` pairs public components with runnable
  examples. `testdata/docs/check-gallery.mjs` exercises 68 live examples
  per client at 1280 and 320 px, including keyboard reveal, concealment
  without plaintext in the DOM, copy feedback and focus after close.
- Paired React and Vue Playwright scenarios in `examples/starter/web/tests/`
  check resource conflicts and sibling drafts in `sections.spec.js`,
  standalone conflicts in `module-composition.spec.js` and
  `catalog-package.spec.js`, and token clearance on navigation plus focus
  return on explicit close in `api-tokens.spec.js`.
