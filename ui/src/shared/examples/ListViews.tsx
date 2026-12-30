import { ListResults, ListTable, ListViews } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <header><ListViews /></header>
      <ListResults><ListTable /></ListResults>
    </>
  )
}
