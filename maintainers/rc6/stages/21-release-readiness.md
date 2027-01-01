# 21 · Review and verify the candidate

- [x] Reconcile all stage outcomes, PRs and consumer evidence with merged
  main. Revisit architecture, test cost and public compatibility, and obtain
  an independent review of the integrated behavior. Resolve remaining findings.
- [x] Prepare coordinated core, adapters, client assets, SDKs and optional
  package versions. Check both upgrade guides, rollback, migrations, clean
  installs and API comparisons. Preserve the trusted baseline.

## Candidate scope

The [stage index](../README.md) links the merged changes. Compare the full
tree to the published RC.5 tag (`dec6e69f`), including the earlier speech
work. Keep the public API and first-schema checks pinned to `129df100`.
These comparisons answer different questions.

| Scope | Checks to retain |
| --- | --- |
| 09–12 | Application boundaries, qualified AuthHub migration ledgers, permission templates, scoped monitor reads, localization and narrow layouts |
| 13–16 | Named routes and policy checks, pre-dispatch refusals, lost command responses, draft and secret lifetime, history, dashboard and upload recovery |
| 17–18 | Independent recovery, per-user operations, package isolation, provider stores, account recovery and opt-in confirmation |
| 19–20 | Public imports, doctor and budgets, installed clients and the [consumer rehearsals](20-consumers.md) |

Keep the Laravel Go host responsible for admission, transaction boundaries,
business effects and retries. Verify the small installation separately from
the full Starter. Review the [EN](../../../docs/upgrading.md) and
[RU](../../../docs/ru/upgrading.md) guides against the
[version set](../../releasing.md#select-a-version-set) and
[migration inventory](../../releasing.md#upgrade-and-migration-inventory).
The first stable release has no preceding stable version. Keep
`upgradeFrom` empty and rehearse the tagged RC.5 upgrade separately.

## Required checks after merge

Run [final verification](../verification.md) on the exact clean squash
commit. Record the reviewed commit and report location in trusted storage
outside Git. Missing evidence blocks readiness.

1. The reviewed tree, merge commit, warm check comparison and signed-off
   review scope. Verify that the merged tree matches the reviewed tree.
2. The RC.5 upgrade matrix for SQLite, PostgreSQL and MySQL with both
   renderers. Inspect the migration, queue, storage and restore results.
3. The complete `flint-verify-*/` directory. Check `verify.json`,
   `report.json`, `rehearsal.json`, command receipts, processor evidence
   and all three patches. Check the five npm archives separately from the
   standalone Go assets.
4. Revalidate the retained report against the same checkout and artifacts
   with the [local command without publication](../../local-release.md#build-or-verify-without-credentials).

Editing the tree to add its own verification result invalidates the report.
Publication requires a separate maintainer decision. A local pass leaves
published-tag verification and stable promotion pending. Review any later
candidate or Laravel Go upgrade separately.
