import { useState } from 'react'
import { IconButton, Tooltip } from '@gratiflow/flint-react'

export default function Example() {
  const [count, setCount] = useState(0)
  return (
    <>
      <Tooltip text="Reload the list">
        {id => <IconButton icon="refresh" label="Refresh" aria-describedby={id}
          onClick={() => setCount(count + 1)} />}
      </Tooltip>
      <output>Refreshes · {count}</output>
    </>
  )
}
