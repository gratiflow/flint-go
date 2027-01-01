# 17 · Isolate maintenance and display application jobs

- [ ] Keep sequential recovery available. Offer bounded, independent
  maintenance where a blocked invitation must not hold up workflows or
  operation cleanup. Prevent overlap for the same task, stop new work on
  cancellation and drain active jobs before closing resources.
- [ ] Extend the optional personal operations list with an authorized summary
  of host-owned jobs. Bind IDs to their source, owner and scope. Provide
  bounded paging, progress, counts, safe detail links and only supported
  cancel or retry actions.
- [ ] Exercise a queued report and an external synchronization. Test ordering,
  stale responses, partial source failure, permission loss and isolation with
  deterministic fakes. Use a process test for shutdown or restart boundaries.
  Keep Laravel queues, workflows, execution and deduplication in the application.
