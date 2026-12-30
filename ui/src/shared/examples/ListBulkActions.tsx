import { ListBulkActions, ListResults, ListTable } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <ListBulkActions />
      <ListResults><ListTable /></ListResults>
    </>
  )
}
