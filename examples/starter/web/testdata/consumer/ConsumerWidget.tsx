import type { CustomWidgetProps } from '@gratiflow/flint-react'

interface ApprovalWidgetData {
  summary: string
  pending: number
}

export default function ConsumerWidget({ data }: CustomWidgetProps<ApprovalWidgetData>) {
  return (
    <div data-consumer-widget="approval-summary">
      <p>{data?.summary}</p>
      <strong>{data?.pending ?? 0}</strong>
    </div>
  )
}
