import { useState } from 'react'
import { CodeEditor } from '@gratiflow/flint-react'

export default function Example() {
  const [snippet, setSnippet] = useState('{"mode": "strict"}')
  return <CodeEditor id="config" language="json" value={snippet} disabled={false} onChange={setSnippet} />
}
