import { ListHeaderActions, ListResults, ListTable } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <header><ListHeaderActions /></header>
      <ListResults><ListTable /></ListResults>
    </>
  )
}
