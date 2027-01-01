# Flint RC.6 work plan

Start at the first open item whose prerequisites have landed. Read the stage
before editing. Compare this checkout with main and the linked pull requests.
A checked item in a branch describes the proposed result. It counts as landed
only when present on main. Release verification and publication are separate.

| Stage | Outcome | Requires | Progress |
| --- | --- | --- | --- |
| [09](stages/09-audit.md) | Compare CRUD and custom panels | RC.5 | Complete at `04d35c63` with follow-up consumer checks |
| [10](stages/10-authhub.md) | Keep the host migration ledger isolated | 09 | [Merged in #45](https://github.com/gratiflow/flint-go/pull/45) |
| [11](stages/11-architecture-access.md) | Reuse rules, verification cost and role templates | 10 | [Merged in #46](https://github.com/gratiflow/flint-go/pull/46) |
| [12](stages/12-monitoring.md) | Readable tables, localization, i18n checks and source access | 11 | [Merged in #47](https://github.com/gratiflow/flint-go/pull/47) |
| [13](stages/13-routing-sdk.md) | Reuse routes, classify requests, preserve reads and guard navigation | 11 | [Merged in #48](https://github.com/gratiflow/flint-go/pull/48) |
| [14](stages/14-commands.md) | Reconcile uncertain commands via host lookup | 13 | [Merged in #49](https://github.com/gratiflow/flint-go/pull/49) |
| [15](stages/15-forms-secrets.md) | Independent drafts, conflict views and public one-time secrets | 13 | [Merged in #50](https://github.com/gratiflow/flint-go/pull/50) |
| [16](stages/16-workspaces.md) | Compose drawers, public history, attention widgets and upload flows | 12, 13 | [Merged in #51](https://github.com/gratiflow/flint-go/pull/51) |
| [17](stages/17-background-operations.md) | Isolate recovery and expose personal external jobs | 14 | [Merged in #52](https://github.com/gratiflow/flint-go/pull/52) |
| [18](stages/18-modularity.md) | Keep Go packages independent, isolate SSO stores and improve [account security (18.4)](stages/18-modularity.md#184--account-security) | 11 | [Merged in #53](https://github.com/gratiflow/flint-go/pull/53) |
| [19](stages/19-developer-experience.md) | Task index, doctor, gzip budgets, presets and upgrade checks | 15–18 | [Merged in #54](https://github.com/gratiflow/flint-go/pull/54) |
| [20](stages/20-consumers.md) | Rehearse upgrades in affected applications | 19 | [Merged in #55](https://github.com/gratiflow/flint-go/pull/55) |
| [21](stages/21-release-readiness.md) | Review the combined change and verify a clean candidate | 20 | [Candidate review and verification](https://github.com/gratiflow/flint-go/pulls?q=is%3Apr+head%3Afeat%2Frc6-stage21) |

```mermaid
flowchart LR
  A["09 Audit"] --> B["10 SSO"] --> C["11 Foundations"]
  C --> D["12 Tables & Monitor"]
  C --> E["13 SDK & Reads"]
  C --> F["18 Packages, SSO & Account Security"]
  E --> G["14 Command Lookup"] --> H["17 Background Ops"]
  E --> I["15 Forms & Secrets"]
  E --> J["16 Compositions & Uploads"]
  D --> J
  F --> K["19 DX & Budgets"]
  H --> K
  I --> K
  J --> K
  K --> L["20 Consumers"] --> M["21 Verify RC.6"]
```

## Continue a stage

1. Read [principles](principles.md), [decisions](decisions.md) and the
   stage checklist. Confirm the smallest failing case or missing workflow.
2. Use a feature branch for each independently reviewable change. Stages
   12, 13 and 18 can proceed in parallel. Start 14 and 15 after 13, 16 after
   both 12 and 13, and 17 after 14. Reconcile dependencies with main before merging and stay on
   public Laravel Go APIs so a future Laravel Go 1.0 review remains clean.
   Pilot affected workflows as they become available.
3. Follow [test selection](testing.md), [client parity](client-parity.md)
   and [verification](verification.md). Include the stage ID, the completed
   items, review outcome, checks, skips and any remaining blockers in the PR.
4. Update this table and the stage checklist in that PR. Link the PR when its
   number is available. If interrupted, record the exact next check and blocker.
   Use [merged PRs](https://github.com/gratiflow/flint-go/pulls?q=is%3Apr+is%3Amerged)
   to reconcile status after a squash. Keep credentials, private application
   names, screenshots and logs in the private verification workspace.
