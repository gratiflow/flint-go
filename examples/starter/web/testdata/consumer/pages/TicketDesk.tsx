import { type ActionDescriptor, type CollectionAction, type PageProps } from '@gratiflow/flint-react'
import ActionDesk from '../ActionDesk'
import type { DeskData } from './actionDesk'

export default function TicketDesk({ page, data, locale }: PageProps<DeskData<ActionDescriptor, CollectionAction>>) {
  return <ActionDesk title={page.title} locale={locale} data={data} tickets={true} />
}
