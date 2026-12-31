import {
  ListCell, ListPagination, ListResults, ListRowActions, ListSearch, WidgetPage, useResourceList,
  type WidgetCommit, type WidgetPageController, type WidgetPageProps,
} from '@gratiflow/flint-react'

function ProcessingCards() {
  const list = useResourceList()
  return <>
    <ListSearch />
    <ListResults>
      {list.rows.map(row => (
        <article key={row.id} aria-label={'Ticket ' + row.id}>
          <ListCell row={row} field="name" />
          <ListRowActions row={row} />
        </article>
      ))}
    </ListResults>
    <ListPagination />
  </>
}

function refreshProcessing(event: WidgetCommit, page: WidgetPageController) {
  if (event.widgetKey === 'confirmed') return page.refresh('processing')
}

export default function OrderDesk(props: WidgetPageProps) {
  return <WidgetPage {...props} overrides={{ processing: ProcessingCards }} onCommitted={refreshProcessing} />
}
