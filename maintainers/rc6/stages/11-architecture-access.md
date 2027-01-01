# 11 · Make extension and access decisions explicit

## 11.1 · Working agreement

- [x] Link the stage index from the agent and contribution guides. Record
  [reuse principles](../principles.md), [testing](../testing.md), client
  parity and the review workflow. Make the next open item discoverable.

## 11.2 · Cost and completeness

- [x] Measure the full warm PR check including the initial UI build. Preserve
  stage durations and exit status. Report differences from comparable main
  runs. Keep SQL and release timings separate.
- [x] Use synthetic runner tests for missing, skipped, filtered, incomplete
  and stale results. Maintain the existing fast feedback path and CI scope.

Follow the [measurement procedure](../../check-performance.md). The common
runner (`scripts/check_all.py --build`) includes the initial build.
`scripts/ui_test_files.mjs` collects file counts during the same Node run.

## 11.3 · Built-in permissions

- [x] Restrict automatic selection to registered resource operations and the
  intended explicit platform permissions. Keep manual selection and clearing.
  Existing saved roles must survive an upgrade.
- [x] Test the exact sets in mixed permission catalogs for bootstrap and
  interactive drafts. Include custom permissions, an empty set and revocation.

## 11.4 · Application templates

- [x] Provide optional named permission sets in Access. Validate declarations,
  constrain suggestions to the actor's assignable keys and show the proposed
  changes before confirmation. Saving still requires current server authority.
- [x] Check an editorial workflow and an operations workflow on both clients.
  Share selection logic, test interactions in the existing role scenario
  and document the public API, localization and upgrade requirements.

Record reviews and final commands in the owning PR.
