# 14 · Reconcile an uncertain command

- [x] Reuse write state, `CommandEditor`, collection planning and result
  lookup. Bind a confirmed attempt to one owner, target, scope and immutable
  input. Prevent double submission. A new revision invalidates consent.
- [x] Keep reconciliation host-owned without introducing a new Flint database
  table. Extend `CommandEditorOptions` with an optional session-scoped opaque
  attempt reference (`requestId`, target key, version only — never payloads,
  proofs, secrets or tokens in browser history or storage) and an optional
  server-backed `lookup` callback reauthorized on every request.
- [x] Simulate a completed invitation and a lost response to an external
  removal. Verify that checking the result on reload or navigation never
  repeats `apply`. If execution is unprovable, keep the attempt locked and
  unresolved. Permit an explicit retry only when `lookup` proves non-execution
  or under a host-declared `idempotent: true` contract with the original input.

## Acceptance evidence

- `command_reconciliation_test.go` checks invitation and external removal
  receipts, actor and scope isolation, revoked access, role preview, stale
  versions and replay with changed input.
- `e2etest/command_reconciliation_restart_test.go` opens the same SQLite file
  in a fresh application. The invitation remains committed and an unconfirmed
  removal stays unknown without another `apply`.
- `ui/tools/commandEditor.test.ts` and `ui/tools/session-history.test.ts` cover
  double submission, late replies, retry locks, reference-only storage and
  cleanup limited to the mount whose session rotated.
- The paired React and Vue flow in `examples/starter/web/tests/actions.spec.js`
  uses `/panel/ui-gallery` for a real independent session binding and an
  opaque stock version. Drop the apply response, reload and verify that
  lookup restores the committed quantity with exactly one apply. Both clients
  use existing browser profiles.
