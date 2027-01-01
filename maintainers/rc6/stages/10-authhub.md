# 10 · Preserve the host migration ledger

- [x] Restore the original PostgreSQL search path before returning control to
  the outer Laravel Go migration transaction. Keep the public API, migration
  name and SSO protocol unchanged.
- [x] Exercise an isolated schema, colliding ledger names, rollback and
  retry, restoration failure and a second run. Inspect both qualified ledgers.
- [x] Verify consumer upgrade behavior with isolated administrative stores.

[PR #45](https://github.com/gratiflow/flint-go/pull/45) landed as `afdf6906`.
The RC.5 adapter predates this fix. The issuer needs no change. Check
[existing installations](../../../docs/admin-auth.md) before retiring a
workaround. Preserve session separation and application migration names.
Never repair ambiguous historical ledgers automatically.
