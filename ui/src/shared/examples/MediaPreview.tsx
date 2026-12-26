import { MediaPreview } from '@gratiflow/flint-react'

export default function Example() {
  return (
    <MediaPreview src="/admin/files/lesson-1" mime="audio/mpeg" alt="Lesson recording" downloadable />
  )
}
