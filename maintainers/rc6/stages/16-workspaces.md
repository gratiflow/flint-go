# 16 · Assemble operator work pages

- [ ] **16.1** Extend request and widget controllers for independent reads.
  Show last success, stale, unavailable, empty and measured zero separately.
  Cancel obsolete loads, pause while hidden or editing and clear sensitive
  data on scope or access loss. Test delayed reads and recovery with a fake clock.
- [ ] **16.2** Compose a list with a drawer, tabs, relationships, files and
  permitted actions using the public SDK. Preserve filters, location, focus
  and scroll. A deep link into a queue attempt or record must recheck access
  and can never execute a command simply by being opened.
- [ ] **16.3** Build a needs-attention example with existing widgets,
  CountFrom and ResourceLink. Display severity, count, age and an authorized
  destination. Cover failed deliveries and unconfirmed operations. Keep
  thresholds and diagnosis in the host.
- [ ] **16.4** Compose a record timeline using History and ExternalSource.
  Recheck scope, masks and pagination. Avoid exposing payloads or enabling
  restoration from a partial event. Check changes from a worker and a user.
- [ ] **16.5** Compare two upload workflows using useTusUpload and onSession.
  Cover multiple files, pause, verified resume, expiry, ownership change and
  uncertain completion. Separate transfer success from processing status and
  never publish a private resume URL. Avoid a second upload transport.

For 16.2–16.5, deliver runnable compositions first. Record whether a repeated
gap still requires a public extension. Share state tests and use paired UI
checks only for interaction across components.
