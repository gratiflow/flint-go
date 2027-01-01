# 17 · Isolate maintenance and display application jobs

## 17.1 · Isolated embedded maintenance

- [x] Keep sequential recovery available in `internal/embeddedbg`. Offer
  bounded, independent non-overlapping maintenance (`IsolatedRecovery`,
  `RecoveryTaskTimeout`, graceful `DrainTimeout`) where a blocked invitation
  must not hold up workflows or operations maintenance. Prevent overlap for
  the same task, stop new work on cancellation and drain active jobs before
  closing resources.

## 17.2 · Actor-scoped external operations

- [x] Extend the optional personal operations center with an explicit
  actor-scoped `operations.ExternalSource` hook (clearly separated from
  system-wide `monitor.Queues`). Bind IDs to `(source, owner, scope)`, provide
  bounded paging, progress, counts, safe `DetailURL` validated inside the
  panel base path, and only declared and authorized cancel or retry actions.
  Keep Laravel queues, workflows, execution and deduplication in the host.

## Test allocation

- **Go unit**: deterministic barrier fakes for `embeddedbg` (blocked invite
  never stalls workflow/ops, non-overlap, cancel, drain) and deterministic
  fakes for `operations.ExternalSource` (queued report + external sync,
  ordering, partial source failure, permission loss, owner/scope isolation,
  unsafe `DetailURL` rejection).
- **Shared TS unit (`ui/tools/operations.test.ts`)**: stale responses,
  progress/counts and conditional cancel/retry controls.
- **Process & Playwright**: one process test for shutdown/drain boundaries;
  extend `operations.spec.js` for authorized personal external jobs and safe
  detail links on both clients.

## Acceptance evidence

- `internal/embeddedbg/recovery_internal_test.go` holds an invitation open
  across several intervals, counts concurrent calls and exercises timeout,
  retry, cancellation and server return. The default sequence keeps its
  original order. `TestRunDrainsEmbeddedRecoveryBeforeClosingDatabase`
  needs the real application lifecycle to check that the database remains
  available until the last cancelled recovery returns.
- `TestExternalOperationsClientCapability` checks legacy and current manifests
  for both clients, native-only installations and local HMR.
- `internal/modules/operations/external*_internal_test.go` covers equal
  timestamps, mixed precision, unread and active totals, partial results,
  destinations and command grants. `TestExternalOperationCenterHTTP` checks
  the web boundary with a real panel, including owner and scope changes.
- The [starter sources](../../../examples/starter/bootstrap/personal_jobs.go)
  demonstrate a queued report and a failed sync. The [integration guide](../../../docs/background-operations.md#show-jobs-from-your-application)
  explains when the host rechecks access and commits the transition.
- `operations.test.ts` and `panelSummaries.test.ts` cover client state, stale
  history, expired cursors and late responses. The paired `operations.spec.js`
  scenarios need a browser
  to observe focus through a poll, keyboard activation, navigation to the
  authorized destination and the effect of revoking a role in another session.
