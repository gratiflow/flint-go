import { MediaPreview } from '@gratiflow/flint-react'

const sampleImage = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='

export default function Example() {
  return (
    <MediaPreview src={sampleImage} mime="image/png" alt="Lesson preview" downloadable />
  )
}
