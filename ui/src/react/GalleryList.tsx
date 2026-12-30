import { router } from '@inertiajs/react'
import { useLayoutEffect, useState, type ReactNode } from 'react'
import { galleryList, previewListVisits } from '../shared/galleryList.ts'
import ResourceListExample from '../shared/examples/ResourceListPage.tsx'

export function GalleryList({ name, children, onBack }: { name: string, children?: ReactNode, onBack: () => void }) {
  const [list, setList] = useState(() => galleryList())
  useLayoutEffect(() => previewListVisits(router, name, setList), [name])
  return <ResourceListExample list={list} onBack={onBack}>{children}</ResourceListExample>
}
