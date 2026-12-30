import { ResourceListPage, type ResourceListProps } from '@gratiflow/flint-react'
import OrdersLayout from './OrdersLayout'

export default function ResourceIndex(props: ResourceListProps) {
  if (props.resource.key !== 'desk-orders-react') return <ResourceListPage {...props} />
  return <ResourceListPage {...props}><OrdersLayout /></ResourceListPage>
}
