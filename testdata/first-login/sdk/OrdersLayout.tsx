import { useState } from 'react'
import {
  ListBulkActions, ListCell, ListFilters, ListHeaderActions, ListPagination, ListResults, ListRowActions,
  ListRowSelect, ListSearch, ListTable, ListTools, ListViews, useResourceList,
} from '@gratiflow/flint-react'

export default function OrdersLayout() {
  const list = useResourceList()
  const [cards, setCards] = useState(false)
  const first = list.rows[0]
  const edit = first && list.rowActions(first).find(command => command.key === 'builtin:edit')
  return <>
    <header><ListSearch /><ListHeaderActions /></header>
    <aside><ListFilters /></aside>
    <section aria-label="Order desk">
      <ListViews /><ListTools /><ListBulkActions />
      {edit && <button type="button" id={'edit-order-' + first.id} disabled={edit.disabled}
        title={edit.reason} onClick={event => edit.run(event.currentTarget)}>Edit first order</button>}
      <button type="button" disabled={list.editingCell} onClick={() => setCards(!cards)}>{cards ? 'Show table' : 'Show cards'}</button>
      {cards && list.rows.some(list.selection.canSelect) &&
        <button type="button" onClick={() => list.selection.selectLoaded()}>Select loaded orders</button>}
      <output aria-label="Selected orders">{list.selection.count}</output>
      <ListResults>
        {cards ? list.rows.map(row => (
          <article key={row.id} aria-label={'Order ' + row.id}>
            <ListRowSelect row={row} />
            <strong><ListCell row={row} field="name" readOnly /></strong>
            <span aria-label="Order amount"><ListCell row={row} field="amount" /></span>
            <dl>{list.visibleFields.map(field => (
              <div key={field.key}>
                <dt>{field.label}</dt>
                <dd><ListCell row={row} field={field.key} /></dd>
              </div>
            ))}</dl>
            <ListRowActions row={row} />
          </article>
        )) : <ListTable />}
      </ListResults>
      <ListPagination />
    </section>
  </>
}
