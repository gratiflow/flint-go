# 21 · Review and verify the candidate

- [ ] Reconcile all stage outcomes, PRs and consumer evidence with merged
  main. Revisit architecture, test cost and public compatibility, and obtain
  an independent review of the integrated behavior. Resolve remaining findings.
- [ ] Prepare coordinated core, adapters, client assets, SDKs and optional
  package versions. Check both upgrade guides, rollback, migrations, clean
  installs and API comparisons. Preserve the trusted baseline.
- [ ] Run [final verification](../verification.md) on the exact clean commit.
  Inspect every required result, both clients, SQL engines, upgrade evidence
  and release patches. Missing evidence blocks readiness.
- [ ] Record the reviewed candidate commit and report location in trusted
  storage. Publication is a separate maintainer action. A later Laravel Go
  release or follow-up candidate needs its own review.
