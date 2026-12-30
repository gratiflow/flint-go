import { ListPagination, ListResults, ListTable } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <ListResults><ListTable /></ListResults>
      <ListPagination />
    </>
  )
}
