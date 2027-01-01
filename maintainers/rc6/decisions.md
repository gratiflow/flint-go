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

Append material decisions with the rejected alternative, observed trade-off
and evidence in the owning PR. Keep deployment-specific decisions in the host.
