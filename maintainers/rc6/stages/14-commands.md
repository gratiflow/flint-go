# 14 · Reconcile an uncertain command

- [ ] Reuse write state, `CommandEditor`, collection planning and result
  lookup. Bind a confirmed attempt to one owner, target, scope and immutable
  input. Prevent double submission. A new revision invalidates consent.
- [ ] Keep reconciliation host-owned without introducing a new Flint database
  table. Extend `CommandEditorOptions` with an optional session-scoped opaque
  attempt reference (`requestId`, target key, version only — never payloads,
  proofs, secrets or tokens in browser history or storage) and an optional
  server-backed `lookup` callback reauthorized on every request.
- [ ] Simulate a completed invitation and a lost response to an external
  removal. Verify that checking the result on reload or navigation never
  repeats `apply`. If execution is unprovable, keep the attempt locked and
  unresolved. Permit an explicit retry only when `lookup` proves non-execution
  or under a host-declared `idempotent: true` contract with the original input.

## Test allocation

- **Go unit**: server `lookup` reauthorization, wrong actor/scope rejection,
  revision mismatch and idempotency verification.
- **Shared TS unit (`ui/tools/commandEditor.test.ts`)**: `sessionStorage`
  sanitization (no payloads/secrets), reload lookup without re-dispatching
  `apply`, late replies, concurrent clicks, denied lookup, unresolved lock and
  explicit idempotent retry.
- **Persistence & Playwright**: at most one focused persistent SQLite fixture
  to prove host-side survival across restart, and extend `actions.spec.js` or
  `custom-pages.spec.js` for one paired reload-after-lost-response flow.
