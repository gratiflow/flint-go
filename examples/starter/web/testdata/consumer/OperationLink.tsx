import { useOperationSummary } from '@gratiflow/flint-react'

export default function OperationLink() {
  const operations = useOperationSummary()
  return operations && <a href={operations.url}>Jobs · {operations.active} active · {operations.unread} unread</a>
}
