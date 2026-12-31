import type { CustomWidgetProps } from '@gratiflow/flint-react'
import InboxLink from './InboxLink'
import OperationLink from './OperationLink'

interface ApprovalWidgetData {
  summary: string
  pending: number
}

export default function ConsumerWidget({ data }: CustomWidgetProps<ApprovalWidgetData>) {
  return (
    <div data-consumer-widget="approval-summary">
      <p>{data?.summary}</p>
      <strong>{data?.pending ?? 0}</strong>
      <div className="flint-actions"><InboxLink /><OperationLink /></div>
    </div>
  )
}
