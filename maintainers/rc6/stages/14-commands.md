# 14 · Reconcile an uncertain command

- [ ] Reuse write state, command editor, collection planning and result lookup.
  Bind a confirmed attempt to one owner, target, scope and immutable input.
  Prevent double submission. A new revision invalidates consent.
- [ ] Provide an optional server-backed status lookup after navigation or
  reload. Expose a safe attempt reference. Reauthorize every lookup. Keep
  payloads, proofs, secrets and tokens out of browser history and storage.
- [ ] Simulate a completed invitation and a lost response to an external
  removal. Verify that checking the result never repeats the mutation.
  If execution is unprovable, keep the attempt unresolved. Permit an explicit
  retry only under a host-provided idempotency contract.
- [ ] Test late replies, concurrent clicks, a different actor and denied
  reads. Use a persistent fixture only to prove survival across restart.
