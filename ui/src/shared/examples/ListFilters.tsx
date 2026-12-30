import { ListFilters, ListResults, ListTable } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <aside><ListFilters /></aside>
      <ListResults><ListTable /></ListResults>
    </>
  )
}
