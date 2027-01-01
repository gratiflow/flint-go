# Evidence for an RC.6 change

1. Record the base commit and expected behavior. Run the focused regression
   and `make check-fast`. Describe cache reuse accurately.
2. Have a non-author review the full change from that base, including tests,
   docs and migration risks. Reproduce findings, correct confirmed defects and
   re-review the affected paths. Review the final candidate before publication.
3. Run `make check` once on the integrated PR candidate. Verify all expected
   stages, modules and both clients. Include SQL evidence for storage changes
   using disposable fixtures. Check docs and reference output when affected.
4. Include outcomes, elapsed time, skips and remaining risks in the PR.
   Merge only via a reviewed feature branch into main after required checks.
   Recheck any changed inputs. An approval for a merge does not publish an RC.
5. Run affected [consumer rehearsals](stages/20-consumers.md) in disposable
   copies. A local replacement proves checkout behavior only. Separately test
   the actual candidate archives and module selection in a clean consumer.
6. On the final clean merged commit run
   `make verify-release VERSION=1.0.0-rc.6` under the
   [release procedure](../releasing.md). This includes ordinary verification.
   Inspect the retained evidence and patches, preserve logs privately and
   invalidate the report if the commit or inputs change.

Use one short evidence entry per PR with stage, base, candidate, checks,
independent review, unresolved items and next step. Do not copy raw output
or private fixtures into the repository.
