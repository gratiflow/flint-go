# 17 · Isolate maintenance and display application jobs

## 17.1 · Isolated embedded maintenance

- [ ] Keep sequential recovery available in `internal/embeddedbg`. Offer
  bounded, independent non-overlapping maintenance (`IsolatedRecovery`,
  `RecoveryTaskTimeout`, graceful `DrainTimeout`) where a blocked invitation
  must not hold up workflows or operations maintenance. Prevent overlap for
  the same task, stop new work on cancellation and drain active jobs before
  closing resources.

## 17.2 · Actor-scoped external operations

- [ ] Extend the optional personal operations center with an explicit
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
