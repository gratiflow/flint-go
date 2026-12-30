import { ListCell, ListResults, ListRowActions, ListRowSelect, useResourceList } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  const list = useResourceList()
  return (
    <ListResults children={
      list.rows.map(row => (
        <article key={row.id}>
          <ListRowSelect row={row} />
          <ListCell row={row} field="product" readOnly />
          <ListRowActions row={row} />
        </article>
      ))
    } />
  )
}
