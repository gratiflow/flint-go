# Flint RC.6 work plan

Start at the first open item whose prerequisites have landed. Read the stage
before editing. Compare this checkout with main and the linked pull requests.
A checked item in a branch describes the proposed result. It counts as landed
only when present on main. Release verification and publication are separate.

| Stage | Outcome | Requires | Progress |
| --- | --- | --- | --- |
| [09](stages/09-audit.md) | Compare CRUD and custom panels | RC.5 | Complete at `04d35c63` with follow-up consumer checks |
| [10](stages/10-authhub.md) | Keep the host migration ledger isolated | 09 | [Merged in #45](https://github.com/gratiflow/flint-go/pull/45) |
| [11](stages/11-architecture-access.md) | Reuse rules, verification cost and role templates | 10 | [Implemented](https://github.com/gratiflow/flint-go/pulls?q=is%3Apr+head%3Afeat%2Frc6-stage11) |
| [12](stages/12-monitoring.md) | Readable tables, localization and source access | 11 | Open |
| [13](stages/13-routing-sdk.md) | Reuse routes, classify requests and guard navigation | 11 | Open |
| [14](stages/14-commands.md) | Confirm uncertain writes across reloads | 13 | Open |
| [15](stages/15-forms-secrets.md) | Independent drafts, settings and one-time values | 13 | Open |
| [16](stages/16-workspaces.md) | Compose lists, details, status and upload controls | 12, 13 | Open |
| [17](stages/17-background-operations.md) | Isolate recovery and display external jobs | 14 | Open |
| [18](stages/18-modularity.md) | Keep Go packages and stores independent | 11 | Open |
| [19](stages/19-developer-experience.md) | Make extensions discoverable and upgrades verifiable | 15–18 | Open |
| [20](stages/20-consumers.md) | Rehearse upgrades in affected applications | 19 | Open |
| [21](stages/21-release-readiness.md) | Review the combined change and verify a clean candidate | 20 | Open |

```mermaid
flowchart LR
  A[09 Audit] --> B[10 SSO] --> C[11 Foundations]
  C --> D[12 Monitoring]
  C --> E[13 SDK]
  C --> F[18 Packages]
  E --> G[14 Commands] --> H[17 Operations]
  E --> I[15 Forms]
  E --> J[16 Work pages]
  D --> J
  F --> K[19 Developer tools]
  H --> K
  I --> K
  J --> K
  K --> L[20 Consumers] --> M[21 Verify RC.6]
```

## Continue a stage

1. Read [principles](principles.md), [decisions](decisions.md) and the
   stage checklist. Confirm the smallest failing case or missing workflow.
2. Use a feature branch for each independently reviewable change. Parallel
   branches may proceed when they own separate concerns. Reconcile dependencies
   with main before merging. Pilot affected workflows as they become available.
3. Follow [test selection](testing.md), [client parity](client-parity.md)
   and [verification](verification.md). Include the stage ID, the completed
   items, review outcome, checks, skips and any remaining blockers in the PR.
4. Update this table and the stage checklist in that PR. Link the PR when its
   number is available. If interrupted, record the exact next check and blocker.
   Use [merged PRs](https://github.com/gratiflow/flint-go/pulls?q=is%3Apr+is%3Amerged)
   to reconcile status after a squash. Keep credentials, private application
   names, screenshots and logs in the private verification workspace.
