import type { CustomWidgetProps as ReactCustom, DashboardWidget as ReactDashboard, Widget as ReactWidget, WidgetPageProps as ReactPage } from '@gratiflow/flint-react'
import type { CustomWidgetProps as VueCustom, DashboardWidget as VueDashboard, Widget as VueWidget, WidgetPageProps as VuePage } from '@gratiflow/flint-vue'

export const attention = [
  {
    key: 'exceptions', title: 'Exceptions', kind: 'table', span: 6,
    table: { columns: [{ key: 'queue', label: 'Queue' }], rows: [{ queue: { text: 'Deliveries', tone: 'danger' } }] },
  },
  {
    key: 'deliveries', title: 'Deliveries', kind: 'list', span: 6,
    items: [{ label: 'Failed', value: 2, detail: 'Critical', tone: 'danger' }],
  },
] satisfies ReactDashboard[] & VueDashboard[]

// Keep existing exhaustive switches valid, including the indirect SDK exports.
type ExistingKind = 'metric' | 'chart' | 'distribution' | 'list' | 'activity' | 'actions' | 'monitor' | 'custom'
export function widgetKind(widget: ReactWidget | VueWidget | ReactCustom['widget'] | VueCustom['widget']): ExistingKind {
  return widget.kind
}

export function pageKind(node: (ReactPage | VuePage)['widgetPage']['widgets'][number]):
  ExistingKind | 'resource-list' | 'command' | 'grid' | 'group' {
  return node.kind
}
