# 09 · Establish the usage baseline

- [x] Compare eight applications, including a legacy module, at `04d35c63`.
  Five of seven modern integrations built their own screens without directly
  declaring a model. All seven used monitoring and widget tables.
- [x] Follow up with RC.5 consumers. Separate a transport policy refusal from
  a lost response. Confirm that an existing custom list's 500-row cap and
  broken headers predated the upgrade.
- [x] Reproduce the PostgreSQL ledger issue and identify operator-visible
  mobile overlap and missing translations.

The sample used Vue. React evidence comes from shipped clients and fixtures.
Keep screenshots, real names, data and detailed consumer logs private. Reuse
the scenarios in [consumer acceptance](20-consumers.md).
