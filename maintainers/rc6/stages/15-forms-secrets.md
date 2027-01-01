# 15 · Preserve independent edits and protect secrets

- [ ] Compose draft guards and section editors for ordinary settings and role
  forms. Track changed fields, reset one field or form and keep edits made
  during a save. Support application comparison and normalization rules.
- [ ] Show the original, local and server values on revision conflict. Keep
  independent sections intact. Distinguish a committed change from failed
  reloading. Let the host describe saved and applied configuration.
- [ ] Expose the existing one-time secret UI in both clients. Support copy,
  concealment, expiry and cleanup on close, navigation, target change,
  permission loss or user change. Keep sensitive values out of persisted
  drafts, page props, snapshots, diagnostics and restoration.
- [ ] Use fake clocks and delayed responses for transitions. Verify DOM
  clearance and focus in the paired browser case. A late reply cannot
  repopulate a retired secret.
