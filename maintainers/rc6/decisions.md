# RC.6 decisions

| Decision | Consequence |
| --- | --- |
| Work against Laravel Go v0.7.0 | Assess 1.0 separately when released. Read that version's bundled upgrade guide before choosing a migration. No speculative dependency change or release date. |
| Prepare the selected improvements for RC.6 | A tested composition can satisfy a stage. Record why a new public symbol was unnecessary. Consider further candidates after evidence from real upgrades. Stable Flint 1.0 awaits a compatible stable Laravel Go. |
| Preserve existing callers by default | Compare public Go, component packages, SDKs and manifests. Contract 9 alone cannot prove capability support. Assess necessary pre-v1 breaks explicitly under the [migration policy](../api-compatibility.md#migration-policy). Never move a baseline to hide a difference. |
| Keep policy on the server | Visibility and client manifests help present controls. Every endpoint still checks current access, owner, scope and record. Optional policies only narrow global access. |
| Share client behavior | Use the same TypeScript model, translation keys and semantics in both clients. Respect explicit operator preferences and retain accessible keyboard paths. |
| Verify before retiring workarounds | Test the same operation before and after removing the workaround in a disposable copy. Keep unrelated safeguards and legacy data. |
| Support extensions through published entry points | Demonstrate a separately installable package. A marketplace and runtime downloading of plugins are outside this candidate. |
| Classify pre-dispatch refusals via `PanelFetchError` | Keep `panelFetch` returning `Promise<Response>` and throw a `TypeError` subclass (`dispatched: false`, machine-readable `code`) consumed by one shared outcome classifier across read and write controllers. Rejected changing the return type (breaking) or matching error strings. |
| Keep standalone `DataGrid` two-mode with `priority` | Preserve Table and Compact card modes without a third mid-width mode that silently hides columns or injects table sub-rows. `priority` orders automatic `summaryFields` and feeds opt-in container-fit switching; explicit `summaryFields`, `GridLayout` and operator toggles always win. |
| Keep Stage 14 command reconciliation host-owned | Extend `CommandEditor` with an opaque session-scoped attempt reference and server-reauthorized `lookup` callback instead of adding a new Flint database table and GC lifecycle. Rejected a core attempt ledger table because hosts already own authoritative domain state across SQL dialects and workflows. |
| Export read-only-capable `HistoryPanel` and `createHistory` | Expose `HistoryPanel` (reactively reloading and aborting stale fetches on `url` change, with optional `onRefresh`) in both SDKs so custom pages can reuse record timelines without `flint.Model`. Rejected keeping history UI private when most audited applications build custom screens. |
| Separate operator queues from personal host jobs | Keep system queue monitoring and dead-letter retries in `monitor.Queues` (`ExternalQueueAdapter`), and restrict `operations.ExternalSource` to actor- and scope-bound personal operations. Rejected merging infrastructure queues into the personal operations inbox. |
| [13.1](stages/13-routing-sdk.md) · Bind `flint.FetchTo` to one named application route | A standalone edit form and a grid row command under nested mounts both needed the original Laravel handler. Require an unambiguous `FetchRoutes` binding and verify `fetchScope` on the client. Widening `flint.To` or `panelRequest` to arbitrary host URLs would lose the panel boundary. |

Append material decisions with the rejected alternative, observed trade-off
and evidence in the owning PR. Keep deployment-specific decisions in the host.
