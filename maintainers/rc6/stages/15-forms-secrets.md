# 15 · Preserve independent edits and protect secrets

- [ ] Build on the already exported `useDraftGuard` and `SectionEditor` for
  ordinary settings and role forms. Add `changedFields`, `resetField(key)`
  and `reset()`, optional `isEqual`/`normalize` rules, and preserve edits made
  during an in-flight save.
- [ ] Show the original, local and server values on revision conflict. Keep
  independent sections intact and clearly distinguish a committed save whose
  follow-up reload failed (`committed` + `reloadFailed`) from an unconfirmed
  write. Leave host-specific deployment/apply status (such as saved vs applied
  daemon config) to host composition with `Badge`/`Alert`/`DescriptionList`.
- [ ] Export the existing `OneTimeSecret` component, `useOneTimeSecret`
  hook/composable and `createOneTimeSecret` controller in both SDKs. Support
  both built-in presets and custom copy, copy feedback, concealment, optional
  expiry timer and immediate cleanup on close, navigation, target or scope
  change, permission loss or user change. Guard with a monotonic generation
  so a late reply can never repopulate a retired secret, and keep secret
  values out of persisted drafts, page props, snapshots, diagnostics and
  history restoration.

## Test allocation

- **Shared TS unit (`ui/tools/sectionEditor.test.ts`,
  `ui/tools/oneTimeSecret.test.ts`)**: `reset`/`resetField`, custom
  `isEqual`/`normalize`, edits during save, 3-way conflict, committed-vs-reload
  failure, fake-clock expiry, concealment, exit/scope/user cleanup and stale
  late-reply rejection.
- **Playwright (extend existing paired specs)**: extend `sections.spec.js` and
  `api-tokens.spec.js` to verify actual DOM clearance of one-time secrets and
  focus return on both clients.
